package platform

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func healthyStatusReporter(t *testing.T) (*StatusReporter, *time.Time, *map[string]DependencyObservation, *BacklogObservation, *bool) {
	t.Helper()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	good := DependencyObservation{Enabled: true, OK: true, CheckedAt: now.Unix(), LastSuccess: now.Unix()}
	dependencies := map[string]DependencyObservation{"rabbitmq": good, "kafka": good}
	backlog := BacklogObservation{Enabled: true, OK: true, CheckedAt: now.Unix(), LastSuccess: now.Unix()}
	paused := false
	reporter := NewStatusReporter(StatusProbes{
		SQL: func(context.Context) error { return nil }, Redis: func(context.Context) error { return nil },
		Dependencies: func() map[string]DependencyObservation { return dependencies },
		Backlog:      func() BacklogObservation { return backlog }, MediaWritesPaused: func() bool { return paused },
	})
	reporter.now = func() time.Time { return now }
	reporter.Refresh(context.Background())
	return reporter, &now, &dependencies, &backlog, &paused
}

func TestStatusReportsHealthyComponentsAndExplicitZeroBacklog(t *testing.T) {
	reporter, _, _, _, _ := healthyStatusReporter(t)
	report := reporter.Report(context.Background())
	if report.Scope != "api" || report.Status != ComponentUp || len(report.Components) != 6 {
		t.Fatalf("unexpected healthy report: %+v", report)
	}
	for name, component := range report.Components {
		if component.Status != ComponentUp {
			t.Errorf("%s status = %+v", name, component)
		}
	}
	for name, capability := range report.Capabilities {
		if capability != ComponentUp {
			t.Errorf("%s capability = %s", name, capability)
		}
	}
	raw, err := json.Marshal(report.Components["outbox"])
	if err != nil || !strings.Contains(string(raw), `"pending":0`) || !strings.Contains(string(raw), `"terminal":0`) {
		t.Fatalf("healthy zeros disappeared: %s, %v", raw, err)
	}
}

func TestStatusReadDoesNotProbeOrExposeRawErrors(t *testing.T) {
	var calls atomic.Int64
	reporter := NewStatusReporter(StatusProbes{SQL: func(context.Context) error {
		calls.Add(1)
		return errors.New("mysql://admin:private-secret@private-host:3306/account_data: raw SQL failure")
	}})
	reporter.Refresh(context.Background())
	for range 100 {
		report := reporter.Report(context.Background())
		if report.Status != ComponentUnavailable || report.Components["mysql"].Reason != "probe_failed" {
			t.Fatalf("failed SQL was not unavailable: %+v", report)
		}
		raw, err := json.Marshal(report)
		if err != nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "mysql://") || strings.Contains(string(raw), "raw SQL") {
			t.Fatalf("raw dependency error leaked: %s, %v", raw, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("report triggered %d probes", calls.Load())
	}
}

func TestStatusRedisAndBrokerFailurePreserveReliableAcceptance(t *testing.T) {
	reporter, now, dependencies, _, _ := healthyStatusReporter(t)
	reporter.probes.Redis = func(context.Context) error { return errors.New("connection failed") }
	(*dependencies)["rabbitmq"] = DependencyObservation{Enabled: true, CheckedAt: now.Unix(), LastSuccess: now.Add(-time.Second).Unix()}
	reporter.Refresh(context.Background())
	report := reporter.Report(context.Background())
	if report.Status != ComponentDegraded || report.Capabilities["online_requests"] != ComponentUp || report.Capabilities["reliable_command_acceptance"] != ComponentUp {
		t.Fatalf("optional outages disabled SQL acceptance: %+v", report)
	}
	if report.Capabilities["cached_reads"] != ComponentDegraded || report.Capabilities["realtime_wakeup"] != ComponentDegraded || report.Capabilities["async_delivery"] != ComponentDegraded {
		t.Fatalf("degraded capabilities were hidden: %+v", report.Capabilities)
	}
}

func TestStatusMissingAndStaleSamplesAreUnknown(t *testing.T) {
	reporter, now, dependencies, backlog, _ := healthyStatusReporter(t)
	*now = now.Add(91 * time.Second)
	reporter.Refresh(context.Background())
	report := reporter.Report(context.Background())
	for _, name := range []string{"rabbitmq", "kafka", "outbox"} {
		if report.Components[name].Status != ComponentUnknown || report.Components[name].Reason != "sample_stale" {
			t.Errorf("stale %s was healthy: %+v", name, report.Components[name])
		}
	}
	if report.Capabilities["async_delivery"] != ComponentUnknown || report.Capabilities["reliable_command_acceptance"] != ComponentUp {
		t.Fatalf("stale diagnostics changed SQL acceptance: %+v", report.Capabilities)
	}
	if report.Components["outbox"].Pending == nil || *report.Components["outbox"].Pending != 0 {
		t.Fatal("stale sample did not retain its explicitly marked last value")
	}
	*dependencies = nil
	*backlog = BacklogObservation{}
	report = reporter.Report(context.Background())
	if report.Components["rabbitmq"].Reason != "not_configured" || report.Components["outbox"].Reason != "not_configured" {
		t.Fatalf("missing sources were not explicit: %+v", report.Components)
	}
}

func TestStatusBacklogFailureDelayAndInvalidNumbers(t *testing.T) {
	for _, test := range []struct {
		name   string
		edit   func(*BacklogObservation)
		status ComponentState
		reason string
	}{
		{"waiting normally", func(b *BacklogObservation) { b.Pending, b.OldestSeconds = 5, 1 }, ComponentUp, "sample_ok"},
		{"old backlog", func(b *BacklogObservation) { b.Pending, b.OldestSeconds = 5, 61 }, ComponentDegraded, "delivery_delayed"},
		{"terminal failure", func(b *BacklogObservation) { b.Terminal = 1 }, ComponentDegraded, "delivery_delayed"},
		{"failed sampler retains values", func(b *BacklogObservation) { b.OK, b.Pending = false, 7 }, ComponentUnavailable, "probe_failed"},
		{"invalid age", func(b *BacklogObservation) { b.OldestSeconds = math.NaN() }, ComponentUnknown, "invalid_sample"},
		{"invalid counter", func(b *BacklogObservation) { b.Pending = -1 }, ComponentUnknown, "invalid_sample"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reporter, _, _, backlog, _ := healthyStatusReporter(t)
			test.edit(backlog)
			got := reporter.Report(context.Background()).Components["outbox"]
			if got.Status != test.status || got.Reason != test.reason {
				t.Fatalf("got %+v, want %s/%s", got, test.status, test.reason)
			}
		})
	}
}

func TestStatusMediaWriteGateStopsOnlyUploadCapability(t *testing.T) {
	reporter, _, _, _, paused := healthyStatusReporter(t)
	*paused = true
	report := reporter.Report(context.Background())
	if report.Components["media"].Reason != "writes_paused" || report.Capabilities["media_uploads"] != ComponentUnavailable || report.Capabilities["reliable_command_acceptance"] != ComponentUp {
		t.Fatalf("media gate was not reflected independently: %+v", report)
	}
	*paused = false
	if reporter.Report(context.Background()).Capabilities["media_uploads"] != ComponentUp {
		t.Fatal("media state should read its current gate without network probes")
	}
}

func TestStatusProbeTimeoutAndParentCancellation(t *testing.T) {
	for _, parentCancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "timeout", true: "parent cancellation"}[parentCancelled], func(t *testing.T) {
			started := make(chan struct{}, 2)
			probe := func(ctx context.Context) error {
				started <- struct{}{}
				if _, ok := ctx.Deadline(); !ok {
					t.Error("probe has no timeout")
				}
				<-ctx.Done()
				return ctx.Err()
			}
			reporter := NewStatusReporter(StatusProbes{SQL: probe, Redis: probe})
			if !parentCancelled {
				reporter.probeTimeout = 10 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() { reporter.Refresh(ctx); close(done) }()
			for range 2 {
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					t.Fatal("bounded probes did not start")
				}
			}
			if parentCancelled {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("probe cancellation did not terminate refresh")
			}
			for _, name := range []string{"mysql", "redis"} {
				if reporter.Report(context.Background()).Components[name].Status != ComponentUnavailable {
					t.Errorf("%s deadline reported healthy", name)
				}
			}
		})
	}
}

func TestStatusDuplicateRefreshAndRunDoNotMultiplySamplers(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	var calls atomic.Int64
	reporter := NewStatusReporter(StatusProbes{SQL: func(context.Context) error {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}})
	firstDone := make(chan struct{})
	go func() { reporter.Refresh(context.Background()); close(firstDone) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first refresh did not start")
	}
	reporter.Refresh(context.Background())
	close(release)
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("released refresh did not stop")
	}
	if calls.Load() != 1 {
		t.Fatalf("overlapping refreshes ran %d probes", calls.Load())
	}
	runStarted := make(chan struct{}, 1)
	reporter = NewStatusReporter(StatusProbes{SQL: func(context.Context) error { runStarted <- struct{}{}; return nil }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan struct{})
	go func() { reporter.Run(ctx); close(runDone) }()
	select {
	case <-runStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background sampler did not start")
	}
	duplicateDone := make(chan struct{})
	go func() { reporter.Run(ctx); close(duplicateDone) }()
	select {
	case <-duplicateDone:
	case <-time.After(2 * time.Second):
		t.Fatal("duplicate Run started another sampler")
	}
	cancel()
	select {
	case <-runDone:
	case <-time.After(2 * time.Second):
		t.Fatal("reporter did not stop")
	}
}

func TestWorkerOfflineAndDelayedCommand(t *testing.T) {
	r, _, deps, b, _ := healthyStatusReporter(t)
	sample := (*deps)["rabbitmq"]
	var consumers int64
	pending := int64(1)
	sample.Consumers, sample.Pending = &consumers, &pending
	(*deps)["rabbitmq"] = sample
	got := r.Report(t.Context())
	if got.Capabilities["async_delivery"] != ComponentDegraded || got.Components["rabbitmq"].Reason != "no_consumers" || got.Capabilities["reliable_command_acceptance"] != ComponentUp {
		t.Fatal(got)
	}
	consumers = 1
	b.CommandSeconds = 31
	got = r.Report(t.Context())
	if got.Capabilities["task_consumption"] != ComponentDegraded || got.Components["outbox"].Reason != "command_delayed" {
		t.Fatal(got)
	}
	b.CommandSeconds = 0
	if got = r.Report(t.Context()); got.Status != ComponentUp {
		t.Fatal(got)
	}
}

func TestCommandDelayWithOtherFailures(t *testing.T) {
	r, _, deps, b, _ := healthyStatusReporter(t)
	sample := (*deps)["rabbitmq"]
	consumers := int64(1)
	sample.Consumers = &consumers
	(*deps)["rabbitmq"] = sample
	b.CommandSeconds = 41
	for _, terminal := range []int64{0, 1} {
		b.Terminal, b.OldestSeconds = terminal, 0
		if terminal == 0 {
			b.OldestSeconds = 65
		}
		got := r.Report(t.Context())
		if got.Components["outbox"].Reason != "delivery_delayed" || got.Capabilities["task_consumption"] != ComponentDegraded || got.Capabilities["async_delivery"] != ComponentDegraded {
			t.Errorf("combined delay: %+v", got)
		}
	}
	b.CommandSeconds = 30
	if got := r.Report(t.Context()); got.Capabilities["task_consumption"] != ComponentUp {
		t.Fatal("unrelated delivery delay must not mark task consumption degraded", got)
	}
	b.CommandSeconds, b.Terminal = 41, 0
	sample.OK = false
	(*deps)["rabbitmq"] = sample
	if got := r.Report(t.Context()); got.Capabilities["task_consumption"] != ComponentUnavailable {
		t.Fatal("command delay masked a broker outage", got)
	}
}
