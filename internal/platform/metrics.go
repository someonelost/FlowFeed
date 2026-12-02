package platform

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type Metrics struct {
	MediaWritesDisabled                                            atomic.Bool
	StreamsActive, StreamsClosed                                   atomic.Int64
	Requests, Errors, Tasks, TaskErrors, Events, EventErrors       atomic.Int64
	timingMu                                                       sync.Mutex
	httpTiming                                                     map[requestLabel]*distribution
	startup, stall                                                 distribution
	frames, dropped, playbackErrors                                uint64
	backlogEnabled                                                 atomic.Bool
	pending, terminal, oldestMillis, backlogSuccess, backlogErrors atomic.Int64
	backlogChecked                                                 atomic.Int64
	backlogOK                                                      atomic.Bool
	diagnostics                                                    diagnosticMetrics
}

// StartTelemetry publishes process-specific health and metrics on a configured
// local/container port. Broker processing metrics must be scraped at their owner,
// rather than reporting unrelated zero values from the API process.
func StartTelemetry(ctx context.Context, addr string, metrics *Metrics) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			slog.Error("telemetry server", "error", err)
		}
	}()
	return nil
}

func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "# TYPE flowfeed_http_requests_total counter\nflowfeed_http_requests_total %d\n# TYPE flowfeed_http_errors_total counter\nflowfeed_http_errors_total %d\n# TYPE flowfeed_tasks_total counter\nflowfeed_tasks_total %d\n# TYPE flowfeed_task_errors_total counter\nflowfeed_task_errors_total %d\n# TYPE flowfeed_events_total counter\nflowfeed_events_total %d\n# TYPE flowfeed_event_errors_total counter\nflowfeed_event_errors_total %d\n", m.Requests.Load(), m.Errors.Load(), m.Tasks.Load(), m.TaskErrors.Load(), m.Events.Load(), m.EventErrors.Load())
	m.writeObservability(w)
	m.writeDiagnostics(w)
}
