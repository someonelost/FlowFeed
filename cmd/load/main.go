// Command load is a bounded local HTTP experiment, not a benchmark claim.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	url := flag.String("url", "http://localhost:8080/api/v1/feed?limit=12", "GET URL")
	workers := flag.Int("c", 8, "concurrency 1..200")
	total := flag.Int("n", 200, "requests 1..100000")
	token := flag.String("token", "", "optional bearer token")
	out := flag.String("out", "", "JSON output path")
	flag.Parse()
	if *workers < 1 || *workers > 200 || *total < 1 || *total > 100000 {
		fmt.Fprintln(os.Stderr, "invalid load bounds")
		os.Exit(2)
	}
	if !strings.HasPrefix(*url, "http://localhost:") && !strings.HasPrefix(*url, "http://127.0.0.1:") {
		fmt.Fprintln(os.Stderr, "load tool is restricted to localhost")
		os.Exit(2)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConns: 200, MaxIdleConnsPerHost: 200}}
	durations := make([]float64, *total)
	jobs := make(chan int)
	var wg sync.WaitGroup
	var failed atomic.Int64
	start := time.Now()
	for i := 0; i < *workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				begin := time.Now()
				req, _ := http.NewRequest("GET", *url, nil)
				if *token != "" {
					req.Header.Set("Authorization", "Bearer "+*token)
				}
				res, err := client.Do(req)
				if err != nil {
					failed.Add(1)
				} else {
					_, copyErr := io.Copy(io.Discard, res.Body)
					res.Body.Close()
					if res.StatusCode != 200 || copyErr != nil {
						failed.Add(1)
					}
				}
				durations[index] = float64(time.Since(begin).Microseconds()) / 1000
			}
		}()
	}
	for i := 0; i < *total; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	elapsed := time.Since(start)
	sort.Float64s(durations)
	p := func(x float64) float64 { return durations[min(len(durations)-1, int(float64(len(durations)-1)*x))] }
	result := map[string]any{"time": time.Now().UTC().Format(time.RFC3339), "go": runtime.Version(), "os": runtime.GOOS, "logical_cpus": runtime.NumCPU(), "url": *url, "requests": *total, "concurrency": *workers, "failed": failed.Load(), "elapsed_seconds": elapsed.Seconds(), "requests_per_second": float64(*total) / elapsed.Seconds(), "p50_ms": p(.5), "p95_ms": p(.95), "p99_ms": p(.99), "note": "local development sample; record DB size, cache state and co-located services before interpreting"}
	b, _ := json.MarshalIndent(result, "", "  ")
	fmt.Println(string(b))
	if *out != "" {
		if err := os.WriteFile(*out, b, 0600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if failed.Load() > 0 {
		os.Exit(1)
	}
}
