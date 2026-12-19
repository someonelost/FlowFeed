package platform

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

func TestDiagnosticMetricsBoundLabelsAndBalanceConcurrentDispatch(t *testing.T) {
	m := &Metrics{}
	m.SetDBStats(func() sql.DBStats {
		return sql.DBStats{MaxOpenConnections: 30, OpenConnections: 8, InUse: 6, Idle: 2, WaitCount: 4, WaitDuration: 150 * time.Millisecond}
	})
	var work sync.WaitGroup
	for i := 0; i < 20; i++ {
		work.Add(1)
		go func() {
			defer work.Done()
			for n := 0; n < 100; n++ {
				m.ObserveDispatch("rabbit", "publish", "started", 0)
				m.ObserveDispatch("rabbit", "publish", "ok", time.Millisecond)
				m.ObserveCache("count", "get", "hit", 2)
			}
		}()
	}
	work.Wait()
	m.ObserveDispatch("user-123", "publish", "ok", time.Second)
	m.ObserveCache("private-video", "get", "hit", 1)
	m.ObserveSourceRead("author", time.Millisecond, nil)
	m.ObserveSourceRead("recommendation", time.Millisecond, nil)
	m.ObserveSourceRead("search", time.Millisecond, context.DeadlineExceeded)
	m.ObserveSourceRead("private-video", time.Millisecond, nil)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	body := w.Body.String()
	for _, want := range []string{
		`strata_dispatch_inflight{target="rabbit"} 0`,
		`strata_dispatch_operations_total{target="rabbit",operation="publish",outcome="ok"} 2000`,
		`strata_cache_operations_total{category="count",operation="get",outcome="hit"} 4000`,
		`strata_sql_pool_wait_seconds_total 0.15`,
		`strata_feed_source_duration_seconds_count{category="author",outcome="ok"} 1`,
		`strata_feed_source_duration_seconds_count{category="recommendation",outcome="ok"} 1`,
		`strata_feed_source_duration_seconds_count{category="search",outcome="timeout"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(body, "user-123") || strings.Contains(body, "private-video") || strings.Contains(body, `outcome="started"`) {
		t.Fatal("unbounded labels or unfinished attempts entered completed observations")
	}
}

type kafkaMonitorFixture struct {
	metadata *kafka.MetadataResponse
	offsets  *kafka.ListOffsetsResponse
	commits  *kafka.OffsetFetchResponse
	failure  error
}

func TestBrokerMonitorMatchesAMQPDefaultCredentials(t *testing.T) {
	for _, test := range []struct{ url, user, password, vhost string }{
		{"amqp://localhost/", "guest", "guest", "/"},
		{"amqp://member@localhost/tenant%2Fregion", "member", "guest", "tenant/region"},
		{"amqp://member:@localhost/", "member", "", "/"},
	} {
		monitor, err := NewBrokerMonitor(BrokerMonitorConfig{RabbitManagementURL: "http://127.0.0.1:15672", RabbitURL: test.url, KafkaBrokers: []string{"127.0.0.1:9092"}, KafkaTopic: "topic"}, &Metrics{})
		if err != nil {
			t.Fatal(err)
		}
		if monitor.username != test.user || monitor.password != test.password || monitor.vhost != test.vhost {
			t.Fatal("monitor changed AMQP credential or vhost defaults")
		}
		monitor.client.CloseIdleConnections()
		monitor.closeKafka()
	}
}

func (f *kafkaMonitorFixture) Metadata(context.Context, *kafka.MetadataRequest) (*kafka.MetadataResponse, error) {
	return f.metadata, f.failure
}
func (f *kafkaMonitorFixture) ListOffsets(context.Context, *kafka.ListOffsetsRequest) (*kafka.ListOffsetsResponse, error) {
	return f.offsets, f.failure
}
func (f *kafkaMonitorFixture) OffsetFetch(context.Context, *kafka.OffsetFetchRequest) (*kafka.OffsetFetchResponse, error) {
	return f.commits, f.failure
}
func validKafkaMonitorFixture() *kafkaMonitorFixture {
	return &kafkaMonitorFixture{metadata: &kafka.MetadataResponse{Topics: []kafka.Topic{{Name: "topic", Partitions: []kafka.Partition{{ID: 0}, {ID: 1}}}}}, offsets: &kafka.ListOffsetsResponse{Topics: map[string][]kafka.PartitionOffsets{"topic": {{Partition: 0, FirstOffset: 5, LastOffset: 15}, {Partition: 1, FirstOffset: 0, LastOffset: 12}}}}, commits: &kafka.OffsetFetchResponse{Topics: map[string][]kafka.OffsetFetchPartition{"topic": {{Partition: 0, CommittedOffset: 8}, {Partition: 1, CommittedOffset: -1}}}}}
}

func TestKafkaMonitorUsesCommittedNextOffsetAndExplicitFirstOffsetFallback(t *testing.T) {
	f := validKafkaMonitorFixture()
	sample, err := readKafkaLag(context.Background(), f, "topic", "group")
	if err != nil || sample != (lagSample{Lag: 19, Missing: 1, Partitions: 2}) {
		t.Fatalf("%+v %v", sample, err)
	}
	f.commits.Topics["topic"][0].CommittedOffset = 2
	if _, err = readKafkaLag(context.Background(), f, "topic", "group"); err == nil {
		t.Fatal("retention loss was silently clamped to zero lag")
	}
	f = validKafkaMonitorFixture()
	f.commits.Topics["topic"] = f.commits.Topics["topic"][:1]
	if _, err = readKafkaLag(context.Background(), f, "topic", "group"); err == nil {
		t.Fatal("missing partition commit response was silently invented")
	}
	f = validKafkaMonitorFixture()
	f.commits.Topics["topic"][0].CommittedOffset = 99
	if _, err = readKafkaLag(context.Background(), f, "topic", "group"); err == nil {
		t.Fatal("offset beyond log end was silently clamped")
	}
}

func TestBrokerSamplingFailureRetainsLastGoodValueAndFreshness(t *testing.T) {
	var failed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "fixture" || password != "only-test" {
			t.Error("missing management authentication")
		}
		if !strings.Contains(r.URL.EscapedPath(), "/api/queues/%2F/") {
			t.Error("root vhost was not path-escaped")
		}
		if failed.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		_, _ = w.Write([]byte(`{"messages_ready":7,"messages_unacknowledged":2,"consumers":1}`))
	}))
	defer server.Close()
	m := &Metrics{}
	monitor, err := NewBrokerMonitor(BrokerMonitorConfig{RabbitManagementURL: server.URL, RabbitURL: "amqp://fixture:only-test@127.0.0.1/", KafkaBrokers: []string{"127.0.0.1:1"}, KafkaTopic: "topic"}, m)
	if err != nil {
		t.Fatal(err)
	}
	defer monitor.client.CloseIdleConnections()
	defer monitor.closeKafka()
	monitor.sample(context.Background(), "rabbitmq")
	first := m.DependencySamples()["rabbitmq"]
	if !first.OK || first.LastSuccess == 0 || m.diagnostics.rabbitQueues[2] != (queueDepth{7, 2, 1}) {
		t.Fatal(first)
	}
	failed.Store(true)
	monitor.sample(context.Background(), "rabbitmq")
	later := m.DependencySamples()["rabbitmq"]
	if later.OK || later.LastSuccess != first.LastSuccess || m.diagnostics.rabbitQueues[2] != (queueDepth{7, 2, 1}) {
		t.Fatal("failed sampling overwrote good values", later)
	}
	monitor.kafka = &kafkaMonitorFixture{failure: errors.New("offline")}
	monitor.sample(context.Background(), "kafka")
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	body := w.Body.String()
	if !strings.Contains(body, `strata_rabbit_messages{queue_role="dead",state="ready"} 7`) || !strings.Contains(body, `strata_broker_sample_ok{broker="rabbitmq"} 0`) || strings.Contains(body, "strata_kafka_consumer_lag ") {
		t.Fatal("stale/unknown samples were presented as healthy zeros", body)
	}
}

func TestRabbitMonitorCancellationBoundsBlockedManagementRequest(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done() }))
	defer server.Close()
	monitor, err := NewBrokerMonitor(BrokerMonitorConfig{RabbitManagementURL: server.URL, RabbitURL: "amqp://fixture:only-test@127.0.0.1/", KafkaBrokers: []string{"127.0.0.1:1"}, KafkaTopic: "topic"}, &Metrics{})
	if err != nil {
		t.Fatal(err)
	}
	defer monitor.client.CloseIdleConnections()
	defer monitor.closeKafka()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { monitor.sample(ctx, "rabbitmq"); close(done) }()
	<-entered
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled sampling did not stop")
	}
}
