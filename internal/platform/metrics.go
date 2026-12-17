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
	CleanupUploadFailures, CleanupAssetFailures                                   atomic.Int64
	CleanupSampleUnix, CleanupOldestSeconds, MediaBudgetBytes, MediaBudgetObjects atomic.Int64
	MediaWritesDisabled                                                           atomic.Bool
	StreamsActive, StreamsClosed                                                  atomic.Int64
	Requests, Errors, Tasks, TaskErrors, Events, EventErrors                      atomic.Int64
	reactionAge, fanoutAge                                                        distribution
	timingMu                                                                      sync.Mutex
	httpTiming                                                                    map[requestLabel]*distribution
	recommendViews, recommendInteractions                                         uint64
	startup, stall, recommendedWatch                                              distribution
	frames, dropped, playbackErrors                                               uint64
	backlogEnabled                                                                atomic.Bool
	pending, terminal, oldestMillis, backlogSuccess, backlogErrors                atomic.Int64
	commandMillis                                                                 atomic.Int64
	backlogChecked                                                                atomic.Int64
	backlogOK                                                                     atomic.Bool
	KafkaOffsetExpired, KafkaOffsetAhead                                          atomic.Int64
	diagnostics                                                                   diagnosticMetrics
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
	fmt.Fprintf(w, "# TYPE strata_http_requests_total counter\nstrata_http_requests_total %d\n# TYPE strata_http_errors_total counter\nstrata_http_errors_total %d\n# TYPE strata_tasks_total counter\nstrata_tasks_total %d\n# TYPE strata_task_errors_total counter\nstrata_task_errors_total %d\n# TYPE strata_events_total counter\nstrata_events_total %d\n# TYPE strata_event_errors_total counter\nstrata_event_errors_total %d\n", m.Requests.Load(), m.Errors.Load(), m.Tasks.Load(), m.TaskErrors.Load(), m.Events.Load(), m.EventErrors.Load())
	m.writeObservability(w)
	m.writeDiagnostics(w)
	fmt.Fprintf(w, "# TYPE strata_media_cleanup_failures_total counter\nstrata_media_cleanup_failures_total{kind=\"upload\"} %d\nstrata_media_cleanup_failures_total{kind=\"asset\"} %d\n", m.CleanupUploadFailures.Load(), m.CleanupAssetFailures.Load())
	if at := m.CleanupSampleUnix.Load(); at != 0 {
		fmt.Fprintf(w, "strata_media_cleanup_sample_unix_seconds %d\nstrata_media_cleanup_oldest_seconds %d\nstrata_media_budget_used_bytes %d\nstrata_media_budget_used_objects %d\n", at, m.CleanupOldestSeconds.Load(), m.MediaBudgetBytes.Load(), m.MediaBudgetObjects.Load())
	}
	fmt.Fprintf(w, "# TYPE strata_kafka_offset_blocked_partitions gauge\nstrata_kafka_offset_blocked_partitions{reason=\"expired\"} %d\nstrata_kafka_offset_blocked_partitions{reason=\"ahead\"} %d\n", m.KafkaOffsetExpired.Load(), m.KafkaOffsetAhead.Load())
}
