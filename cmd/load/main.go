// Command load performs bounded local GET experiments, not capacity claims.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"flowfeed/internal/localhttp"
)

const maxExperiment = 10 * time.Minute

type urlsFlag []string

func (u *urlsFlag) String() string         { return strings.Join(*u, ", ") }
func (u *urlsFlag) Set(value string) error { *u = append(*u, value); return nil }

type config struct {
	URLs                      []string
	Requests, Workers, Warmup int
	Duration, Timeout         time.Duration
	Rate                      float64
	MaxBody                   int64
	Token, Output             string
}

func parseConfig(args []string, stderr io.Writer, getenv func(string) string) (config, error) {
	var c config
	var urls urlsFlag
	fs := flag.NewFlagSet("load", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Var(&urls, "url", "GET loopback URL; repeat for round-robin targets (default http://localhost:8080/api/v1/feed?limit=12)")
	fs.IntVar(&c.Requests, "n", 200, "request limit 1..100000; default 100000 in duration mode")
	fs.IntVar(&c.Workers, "c", 8, "concurrency 1..200")
	fs.DurationVar(&c.Duration, "duration", 0, "measurement scheduling duration up to 10m; zero uses request count")
	fs.Float64Var(&c.Rate, "rate", 0, "global requests/second, 0 unlimited or 0.1..10000; default 10 in duration mode")
	fs.IntVar(&c.Warmup, "warmup", 0, "sequential warmup requests 0..100, excluded from measurement")
	fs.DurationVar(&c.Timeout, "timeout", 10*time.Second, "per-request total timeout 10ms..30s")
	fs.Int64Var(&c.MaxBody, "max-body", 2<<20, "maximum response body bytes 1..16777216")
	fs.StringVar(&c.Token, "token", "", "optional Bearer token (prefer FLOWFEED_LOAD_TOKEN); not written to report")
	fs.StringVar(&c.Output, "out", "", "optional JSON output path")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() != 0 {
		return c, errors.New("unexpected positional arguments")
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if c.Duration > 0 {
		if !set["n"] {
			c.Requests = 100000
		}
		if !set["rate"] {
			c.Rate = 10
		}
	}
	if len(urls) == 0 {
		urls = []string{"http://localhost:8080/api/v1/feed?limit=12"}
	}
	c.URLs = urls
	if !set["token"] {
		c.Token = getenv("FLOWFEED_LOAD_TOKEN")
	}
	if c.Requests < 1 || c.Requests > 100000 || c.Workers < 1 || c.Workers > 200 || c.Warmup < 0 || c.Warmup > 100 ||
		c.Duration < 0 || c.Duration > maxExperiment || c.Timeout < 10*time.Millisecond || c.Timeout > 30*time.Second ||
		c.Rate < 0 || (c.Rate > 0 && c.Rate < .1) || c.Rate > 10000 || math.IsNaN(c.Rate) || math.IsInf(c.Rate, 0) || c.MaxBody < 1 || c.MaxBody > 16<<20 || len(c.URLs) > 16 {
		return c, errors.New("invalid load bounds; use -h for request, duration, concurrency, rate and body limits")
	}
	if strings.ContainsAny(c.Token, "\r\n") {
		return c, errors.New("invalid Bearer token")
	}
	for index, raw := range c.URLs {
		if _, err := localhttp.ValidateURL(raw); err != nil {
			return c, fmt.Errorf("target %d: %w", index+1, err)
		}
	}
	return c, nil
}

type percentiles struct {
	P50 *float64 `json:"p50_ms"`
	P95 *float64 `json:"p95_ms"`
	P99 *float64 `json:"p99_ms"`
}
type targetResult struct {
	URL      string         `json:"url"`
	Requests int            `json:"requests"`
	Failed   int            `json:"failed"`
	Statuses map[string]int `json:"http_statuses"`
	percentiles
}
type warmupResult struct {
	Requested int `json:"requested"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
}
type report struct {
	Time              string         `json:"time"`
	Go                string         `json:"go"`
	OS                string         `json:"os"`
	CPUs              int            `json:"logical_cpus"`
	URL               string         `json:"url,omitempty"`
	Targets           []targetResult `json:"targets"`
	RequestLimit      int            `json:"request_limit"`
	Requests          int            `json:"requests"`
	Concurrency       int            `json:"concurrency"`
	Failed            int            `json:"failed"`
	Statuses          map[string]int `json:"http_statuses"`
	Errors            map[string]int `json:"errors"`
	Warmup            warmupResult   `json:"warmup"`
	RequestedDuration float64        `json:"requested_duration_seconds"`
	SchedulingElapsed float64        `json:"scheduling_elapsed_seconds"`
	Elapsed           float64        `json:"elapsed_seconds"`
	Rate              float64        `json:"configured_requests_per_second"`
	Throughput        float64        `json:"requests_per_second"`
	Termination       string         `json:"termination_reason"`
	Early             bool           `json:"early_stop"`
	DurationCompleted bool           `json:"duration_completed"`
	MaxBody           int64          `json:"max_response_body_bytes"`
	percentiles
	Note string `json:"note"`
}

func reportURL(raw string) string {
	u, _ := url.Parse(raw)
	query := u.Query()
	for key := range query {
		switch strings.ToLower(key) {
		case "token", "access_token", "api_key", "apikey", "password", "secret", "authorization":
			query.Set(key, "[REDACTED]")
		}
	}
	u.RawQuery = query.Encode()
	return u.String()
}

func quantiles(values []float64) percentiles {
	if len(values) == 0 {
		return percentiles{}
	}
	sort.Float64s(values)
	p := func(f float64) *float64 { value := values[int(float64(len(values)-1)*f)]; return &value }
	return percentiles{p(.5), p(.95), p(.99)}
}

type sample struct {
	target, status int
	elapsed        float64
	failure        string
}

func perform(ctx context.Context, client *http.Client, c config, index int) sample {
	begin := time.Now()
	s := sample{target: index}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URLs[index], nil)
	if err == nil && c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	var response *http.Response
	if err == nil {
		response, err = client.Do(req)
	}
	if err != nil {
		s.failure = "transport"
		var netError net.Error
		if errors.Is(err, context.Canceled) {
			s.failure = "canceled"
		} else if errors.As(err, &netError) && netError.Timeout() {
			s.failure = "timeout"
		}
	} else {
		s.status = response.StatusCode
		n, copyErr := io.Copy(io.Discard, io.LimitReader(response.Body, c.MaxBody+1))
		_ = response.Body.Close()
		if n > c.MaxBody {
			s.failure = "body_limit"
		} else if copyErr != nil {
			s.failure = "response_body"
		} else if response.StatusCode != http.StatusOK {
			s.failure = "http_status"
		}
	}
	s.elapsed = float64(time.Since(begin).Nanoseconds()) / float64(time.Millisecond)
	return s
}

type scheduling struct {
	reason  string
	elapsed time.Duration
}

func schedule(ctx context.Context, c config, jobs chan<- int) scheduling {
	defer close(jobs)
	start := time.Now()
	limit := c.Duration
	if limit == 0 {
		limit = maxExperiment
	}
	window, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	reason := func() scheduling {
		name := "duration_elapsed"
		if ctx.Err() != nil {
			name = "canceled"
		} else if c.Duration == 0 {
			name = "time_limit"
		}
		return scheduling{name, time.Since(start)}
	}
	for issued := 0; issued < c.Requests; issued++ {
		if issued > 0 && c.Rate > 0 {
			timer := time.NewTimer(time.Duration(float64(time.Second) / c.Rate))
			select {
			case <-window.Done():
				timer.Stop()
				return reason()
			case <-timer.C:
			}
		}
		if window.Err() != nil {
			return reason()
		}
		select {
		case <-window.Done():
			return reason()
		case jobs <- issued:
		}
	}
	return scheduling{"request_limit", time.Since(start)}
}

func experiment(ctx context.Context, c config) report {
	r := report{Time: time.Now().UTC().Format(time.RFC3339), Go: runtime.Version(), OS: runtime.GOOS, CPUs: runtime.NumCPU(),
		RequestLimit: c.Requests, Concurrency: c.Workers, Rate: c.Rate, RequestedDuration: c.Duration.Seconds(), MaxBody: c.MaxBody,
		Statuses: map[string]int{}, Errors: map[string]int{}, Warmup: warmupResult{Requested: c.Warmup},
		Note: "Local GET sample; record data scale, cache state and co-located services. Elapsed includes bounded in-flight drain; scheduling duration excludes warmup. Percentiles include failed attempts. No capacity or distributed-failure guarantee."}
	for _, raw := range c.URLs {
		r.Targets = append(r.Targets, targetResult{URL: reportURL(raw), Statuses: map[string]int{}})
	}
	if len(c.URLs) == 1 {
		r.URL = r.Targets[0].URL
	}
	client := localhttp.NewClient(c.Timeout, c.Workers)
	defer client.CloseIdleConnections()
	warmctx, cancelWarm := context.WithTimeout(ctx, 30*time.Second)
	for index := 0; index < c.Warmup; index++ {
		if warmctx.Err() != nil {
			break
		}
		s := perform(warmctx, client, c, index%len(c.URLs))
		r.Warmup.Completed++
		if s.failure != "" {
			r.Warmup.Failed++
			break
		}
	}
	cancelWarm()
	if r.Warmup.Completed < c.Warmup || r.Warmup.Failed > 0 || ctx.Err() != nil {
		r.Termination, r.Early = "warmup_failed", true
		if ctx.Err() != nil {
			r.Termination = "canceled"
		}
		return r
	}
	start := time.Now()
	jobs, results := make(chan int), make(chan sample, c.Workers)
	var workers sync.WaitGroup
	for worker := 0; worker < c.Workers; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				results <- perform(ctx, client, c, index%len(c.URLs))
			}
		}()
	}
	ended := make(chan scheduling, 1)
	go func() { ended <- schedule(ctx, c, jobs) }()
	go func() { workers.Wait(); close(results) }()
	all := make([]float64, 0, c.Requests)
	targetLatencies := make([][]float64, len(c.URLs))
	for s := range results {
		r.Requests++
		r.Targets[s.target].Requests++
		all = append(all, s.elapsed)
		targetLatencies[s.target] = append(targetLatencies[s.target], s.elapsed)
		if s.status > 0 {
			key := strconv.Itoa(s.status)
			r.Statuses[key]++
			r.Targets[s.target].Statuses[key]++
		}
		if s.failure != "" {
			r.Failed++
			r.Targets[s.target].Failed++
			r.Errors[s.failure]++
		}
	}
	end := <-ended
	r.Elapsed, r.SchedulingElapsed, r.Termination = time.Since(start).Seconds(), end.elapsed.Seconds(), end.reason
	if ctx.Err() != nil {
		r.Termination = "canceled"
	}
	r.DurationCompleted = c.Duration > 0 && r.Termination == "duration_elapsed"
	r.Early = (c.Duration > 0 && !r.DurationCompleted) || (c.Duration == 0 && r.Requests < c.Requests)
	if r.Elapsed > 0 {
		r.Throughput = float64(r.Requests) / r.Elapsed
	}
	r.percentiles = quantiles(all)
	for index := range r.Targets {
		r.Targets[index].percentiles = quantiles(targetLatencies[index])
	}
	return r
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	c, err := parseConfig(args, stderr, getenv)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	r := experiment(ctx, c)
	raw, err := json.MarshalIndent(r, "", "  ")
	if err == nil && c.Output != "" {
		err = os.WriteFile(c.Output, append(raw, '\n'), 0600)
	}
	if err != nil {
		fmt.Fprintln(stderr, "cannot write load report")
		return 1
	}
	if _, err = fmt.Fprintln(stdout, string(raw)); err != nil {
		fmt.Fprintln(stderr, "cannot write load report")
		return 1
	}
	if r.Failed > 0 || r.Warmup.Failed > 0 || r.Early || r.Termination == "canceled" {
		return 1
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}
