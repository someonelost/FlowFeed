package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flowfeed/internal/platform"
)

func TestStatusOutageDoesNotChangeSQLReadiness(t *testing.T) {
	s, h, repo, _ := testServer(t)
	now := time.Now().Unix()
	reporter := platform.NewStatusReporter(platform.StatusProbes{
		SQL:   repo.Ping,
		Redis: func(context.Context) error { return errors.New("redis://private-password@private-host") },
		Dependencies: func() map[string]platform.DependencyObservation {
			return map[string]platform.DependencyObservation{
				"rabbitmq": {Enabled: true, CheckedAt: now}, "kafka": {Enabled: true, CheckedAt: now},
			}
		},
		Backlog: func() platform.BacklogObservation {
			return platform.BacklogObservation{Enabled: true, OK: true, CheckedAt: now, LastSuccess: now}
		},
		MediaWritesPaused: func() bool { return false },
	})
	reporter.Refresh(context.Background())
	s.Diagnostics = reporter.Report
	w := request(h, "GET", "/statusz", "", "", "", false)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("bad status response: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	var report platform.StatusReport
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Status != platform.ComponentDegraded || report.Capabilities["reliable_command_acceptance"] != platform.ComponentUp || report.Capabilities["async_delivery"] != platform.ComponentDegraded {
		t.Fatalf("incorrect degradation: %+v", report)
	}
	if strings.Contains(w.Body.String(), "private-") {
		t.Fatal("raw dependency error leaked")
	}
	if got := request(h, "GET", "/readyz", "", "", "", false); got.Code != http.StatusOK {
		t.Fatalf("optional outage disabled readiness: %d %s", got.Code, got.Body.String())
	}
}

func TestStatusSQLFailureLeavesLivenessAndReportsNoSecrets(t *testing.T) {
	s, h, repo, _ := testServer(t)
	repo.pingErr = errors.New("mysql://secret-password@hidden-host:3306/private_db raw SQL")
	reporter := platform.NewStatusReporter(platform.StatusProbes{SQL: repo.Ping})
	reporter.Refresh(context.Background())
	s.Diagnostics = reporter.Report
	if got := request(h, "GET", "/readyz", "", "", "", false); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("SQL failure readyz = %d", got.Code)
	}
	if got := request(h, "GET", "/healthz", "", "", "", false); got.Code != http.StatusOK {
		t.Fatalf("liveness depends on SQL: %d", got.Code)
	}
	got := request(h, "GET", "/statusz", "", "", "", false)
	if !strings.Contains(got.Body.String(), `"status":"unavailable"`) || strings.Contains(got.Body.String(), "secret-") || strings.Contains(got.Body.String(), "hidden-host") || strings.Contains(got.Body.String(), "raw SQL") {
		t.Fatalf("unsafe failure report: %s", got.Body.String())
	}
}

func TestStatusWithoutProviderIsUnknownAndRepeatedRequestsDoNotProbe(t *testing.T) {
	s, h, _, _ := testServer(t)
	got := request(h, "GET", "/statusz", "", "", "", false)
	var report platform.StatusReport
	if err := json.Unmarshal(got.Body.Bytes(), &report); err != nil || report.Status != platform.ComponentUnknown {
		t.Fatalf("unconfigured diagnostics was healthy: %s %v", got.Body.String(), err)
	}
	var calls atomic.Int64
	reporter := platform.NewStatusReporter(platform.StatusProbes{SQL: func(context.Context) error { calls.Add(1); return nil }})
	reporter.Refresh(context.Background())
	s.Diagnostics = reporter.Report
	for range 5 {
		if got := request(h, "GET", "/statusz", "", "", "", false); got.Code != http.StatusOK {
			t.Fatal(got.Code)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("HTTP handler ran %d probes", calls.Load())
	}
}
