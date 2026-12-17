package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testConfig(t *testing.T, args ...string) config {
	t.Helper()
	c, err := parseConfig(args, io.Discard, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConfigPreservesCountModeAndBoundsDurationMode(t *testing.T) {
	legacy := testConfig(t, "-url", "http://localhost:18710")
	if legacy.Requests != 200 || legacy.Workers != 8 || legacy.Duration != 0 || legacy.Rate != 0 {
		t.Fatal("legacy defaults changed")
	}
	duration := testConfig(t, "-duration", "60s", "-url", "http://localhost:18710")
	if duration.Requests != 100000 || duration.Rate != 10 {
		t.Fatal("duration defaults must allow the time window with conservative pacing")
	}
	c := testConfig(t, "-duration", "60s", "-n", "3", "-rate", "0", "-url", "http://localhost:18710/a", "-url", "http://localhost:18710/b")
	if c.Requests != 3 || c.Rate != 0 || len(c.URLs) != 2 || !strings.HasSuffix(c.URLs[1], "/b") {
		t.Fatal("explicit limits/targets lost")
	}
	anonymous, err := parseConfig([]string{"-url", "http://localhost:18710", "-token", ""}, io.Discard, func(string) string { return "environment-token" })
	if err != nil || anonymous.Token != "" {
		t.Fatal("explicit anonymous mode must override an environment token")
	}
	for _, args := range [][]string{
		{"-n", "0"}, {"-c", "201"}, {"-duration", "11m"}, {"-rate", "NaN"}, {"-rate", "0.00001"},
		{"-warmup", "101"}, {"-max-body", "0"}, {"-timeout", "31s"}, {"-url", "http://localhost:8080@evil.example/"}, {"unexpected"},
	} {
		if _, err := parseConfig(append([]string{"-url", "http://localhost:18710"}, args...), io.Discard, func(string) string { return "" }); err == nil {
			t.Errorf("unbounded config accepted: %v", args)
		}
	}
}

func TestRejectMissingOrDailyTarget(t *testing.T) {
	for _, args := range [][]string{nil, {"-url", "http://localhost"}, {"-url", "http://127.0.0.1:8080/"}, {"-url", "http://localhost:18710", "-url", "http://[::1]:08080/"}} {
		if _, err := parseConfig(args, io.Discard, func(string) string { return "" }); err == nil {
			t.Errorf("unsafe target accepted: %v", args)
		}
	}
}

func TestMixedTargetsReportStatusesAndBodyLimits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			_, _ = io.WriteString(w, strings.Repeat("x", 100))
		case "/limited":
			w.WriteHeader(429)
		default:
			_, _ = io.WriteString(w, "ok")
		}
	}))
	defer server.Close()
	c := testConfig(t, "-n", "6", "-c", "2", "-max-body", "64", "-url", server.URL+"/ok", "-url", server.URL+"/big", "-url", server.URL+"/limited")
	r := experiment(context.Background(), c)
	if r.Requests != 6 || r.Failed != 4 || r.Statuses["200"] != 4 || r.Statuses["429"] != 2 || r.Errors["body_limit"] != 2 || r.Errors["http_status"] != 2 {
		t.Fatalf("wrong outcome counts: %+v", r)
	}
	if r.Early || r.DurationCompleted || r.Termination != "request_limit" || r.P95 == nil {
		t.Fatal("count completion or measured quantiles wrong")
	}
	for _, target := range r.Targets {
		if target.Requests != 2 || target.P50 == nil {
			t.Fatal("round-robin per-target counts/latencies missing")
		}
	}
}

func TestWarmupIsExcludedFromMeasuredRequests(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	r := experiment(context.Background(), testConfig(t, "-url", server.URL, "-warmup", "3", "-n", "6", "-c", "2"))
	if requests.Load() != 9 || r.Requests != 6 || r.Warmup.Completed != 3 || r.Warmup.Failed != 0 {
		t.Fatalf("warmup polluted measurement: %+v", r)
	}
}

func TestDurationWindowAndEarlyRequestCapAreDistinct(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	c := testConfig(t, "-url", server.URL, "-duration", "60ms", "-rate", "100", "-n", "1000")
	r := experiment(context.Background(), c)
	if !r.DurationCompleted || r.Early || r.Termination != "duration_elapsed" || r.SchedulingElapsed < c.Duration.Seconds() || r.Requests == 0 || r.Requests >= c.Requests {
		t.Fatalf("duration not honestly measured: %+v", r)
	}
	c = testConfig(t, "-url", server.URL, "-duration", "1s", "-rate", "0", "-n", "1")
	r = experiment(context.Background(), c)
	if r.DurationCompleted || !r.Early || r.Termination != "request_limit" || r.Requests != 1 {
		t.Fatalf("request cap masquerades as full duration: %+v", r)
	}
}

func TestPacingAndConcurrencyRemainBounded(t *testing.T) {
	var active, peak atomic.Int64
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		for previous := peak.Load(); n > previous && !peak.CompareAndSwap(previous, n); previous = peak.Load() {
		}
		defer active.Add(-1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}))
	defer server.Close()
	c := testConfig(t, "-url", server.URL, "-n", "12", "-c", "3")
	done := make(chan report, 1)
	go func() { done <- experiment(context.Background(), c) }()
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("three work slots did not start")
		}
	}
	close(release)
	r := <-done
	if r.Failed != 0 || r.Requests != 12 || peak.Load() != 3 {
		t.Fatalf("concurrency overflow or lost work: peak=%d report=%+v", peak.Load(), r)
	}
	c = testConfig(t, "-url", server.URL, "-n", "3", "-rate", "100")
	r = experiment(context.Background(), c)
	if r.Requests != 3 || r.SchedulingElapsed < .02 {
		t.Fatal("pacing was bypassed")
	}
}

func TestCancellationAndTimeoutAreReportedWithoutFillingLatencyZeros(t *testing.T) {
	started := make(chan struct{}, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { started <- struct{}{}; <-r.Context().Done() }))
	defer server.Close()
	c := testConfig(t, "-url", server.URL, "-n", "100", "-c", "2")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan report, 1)
	go func() { done <- experiment(ctx, c) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("request never started")
	}
	cancel()
	select {
	case r := <-done:
		if r.Termination != "canceled" || !r.Early || r.Requests >= 100 || r.Failed == 0 {
			t.Fatalf("cancellation not reflected: %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("load did not stop on cancellation")
	}
	r := experiment(context.Background(), testConfig(t, "-url", server.URL, "-n", "1", "-timeout", "10ms"))
	if r.Errors["timeout"] != 1 || r.Requests != 1 {
		t.Fatalf("timeout not classified: %+v", r)
	}
	alreadyCanceled, stop := context.WithCancel(context.Background())
	stop()
	r = experiment(alreadyCanceled, c)
	if r.Requests != 0 || r.P50 != nil || r.P95 != nil || r.Termination != "canceled" {
		t.Fatal("empty measurement produced fabricated latency values")
	}
}

func TestCLIProducesOnlyJSONAndOmitsCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer header-secret" {
			t.Error("token not supplied to authorized target")
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	output := filepath.Join(t.TempDir(), "sample.json")
	code := run(context.Background(), []string{"-url", server.URL + "/?token=query-secret", "-n", "1", "-out", output}, &stdout, &stderr, func(string) string { return "header-secret" })
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("CLI failed code=%d stderr=%s", code, stderr.String())
	}
	for _, secret := range []string{"header-secret", "query-secret"} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Fatal("credential leaked to retained output")
		}
	}
	var r report
	decoder := json.NewDecoder(&stdout)
	if err := decoder.Decode(&r); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatal("non-JSON text mixed into stdout")
	}
	file, err := os.ReadFile(output)
	if err != nil || !json.Valid(file) {
		t.Fatal("JSON report not saved")
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"-c", "0"}, &stdout, &stderr, func(string) string { return "" }); code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatal("invalid arguments did not use stderr/exit 2")
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"-h"}, &stdout, &stderr, func(string) string { return "" }); code != 0 || stdout.Len() != 0 {
		t.Fatal("help output changed JSON stream")
	}
}

func TestWarmupFailureStopsBeforeMeasurement(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer server.Close()
	r := experiment(context.Background(), testConfig(t, "-url", server.URL, "-n", "3", "-warmup", "2"))
	if r.Termination != "warmup_failed" || r.Warmup.Failed != 1 || r.Requests != 0 || r.P99 != nil {
		t.Fatal("failed warmup was included as a measured sample")
	}
}
