package messaging

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/platform"
	"github.com/segmentio/kafka-go"
)

type handlerFunc func(context.Context, domain.Event) error

func (f handlerFunc) Handle(ctx context.Context, e domain.Event) error { return f(ctx, e) }

func TestBehaviorReaderTracksLateTopics(t *testing.T) {
	c := behaviorReaderConfig([]string{"broker:9092"}, "events", "group")
	if !c.WatchPartitionChanges || c.PartitionWatchInterval > 5*time.Second {
		t.Fatal("late-created topics can leave an empty assignment indefinitely")
	}
	if c.CommitInterval != 0 || c.StartOffset != kafka.FirstOffset {
		t.Fatal("manual synchronous commit and historical first read required")
	}
}

func TestBehaviorValidation(t *testing.T) {
	e := domain.Event{ID: "event", Type: "behavior.recorded", OccurredAt: 1, Data: domain.EventData{VideoID: 1, ActorID: 2, Kind: "view", Delta: 1}}
	if !validBehaviorEvent(e) {
		t.Fatal("valid view rejected")
	}
	cases := []domain.Event{e, e, e, e, e, e}
	cases[0].ID = ""
	cases[1].Data.Delta = 0
	cases[2].Data.ActorID = 0
	cases[3].Data.Kind = "unknown"
	cases[4].Data.Duration = 1
	cases[5].OccurredAt = 0
	for i, c := range cases {
		if validBehaviorEvent(c) {
			t.Fatalf("invalid case %d accepted", i)
		}
	}
	e.Data.Kind = "watch"
	e.Data.Duration = 300000
	if !validBehaviorEvent(e) {
		t.Fatal("watch limit rejected")
	}
	e.Data.Duration++
	if validBehaviorEvent(e) {
		t.Fatal("unbounded watch accepted")
	}
}

// Integration uses a unique disposable topic/group and never touches application
// offsets. An empty early assignment is reproduced before producer publication.
func TestKafkaLateTopicRetryAndCommitIntegration(t *testing.T) {
	raw := os.Getenv("FLOWFEED_TEST_KAFKA")
	if raw == "" {
		t.Skip("FLOWFEED_TEST_KAFKA not set; real Kafka integration not executed")
	}
	brokers := strings.Split(raw, ",")
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	topic := "flowfeed.test." + suffix
	group := "flowfeed.test.consumer." + suffix
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	client := &kafka.Client{Addr: kafka.TCP(brokers...), Timeout: 2 * time.Second}
	var calls atomic.Int64
	entered := make(chan struct{})
	release := make(chan struct{})
	handled := make(chan string, 2)
	h := handlerFunc(func(ctx context.Context, e domain.Event) error {
		n := calls.Add(1)
		if e.ID == "first" {
			if n == 1 {
				return errors.New("simulated transient database failure")
			}
			if n == 2 {
				close(entered)
			}
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		handled <- e.ID
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- runConsumerGroup(ctx, brokers, topic, group, h, &platform.Metrics{}) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("consumer did not stop")
		}
	})
	// The consumer is started before any producer. Production waits for metadata
	// visibility before joining, so no empty assignment can become permanent.
	w := KafkaWriter(brokers, topic)
	defer w.Close()
	event := domain.Event{ID: "first", Type: "behavior.recorded", Target: "kafka", OccurredAt: time.Now().UnixMilli(), Data: domain.EventData{VideoID: 123, ActorID: 1, Kind: "view", Delta: 1}}
	var publishErr error
	if err := until(ctx, func() bool { publishErr = PublishKafka(ctx, w, event); return publishErr == nil }); err != nil {
		t.Fatal("publish late topic:", publishErr, err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("late topic was never consumed:", ctx.Err())
	}
	if calls.Load() < 2 {
		t.Fatal("transient failure was not retried")
	}
	resp, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{GroupID: group, Topics: map[string][]int{topic: {0, 1, 2}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range resp.Topics[topic] {
		if p.CommittedOffset > 0 {
			t.Fatal("offset committed before handler success")
		}
	}
	close(release)
	select {
	case id := <-handled:
		if id != "first" {
			t.Fatal(id)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := until(ctx, func() bool {
		resp, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{GroupID: group, Topics: map[string][]int{topic: {0, 1, 2}}})
		if err != nil {
			return false
		}
		for _, p := range resp.Topics[topic] {
			if p.CommittedOffset > 0 {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("successful handler was not committed:", err)
	}
	// Poison records must be preserved in the dead topic while allowing a later
	// valid record on the same key/partition to advance.
	if err := w.WriteMessages(ctx, kafka.Message{Key: []byte("123"), Value: []byte(`{"id":"invalid","type":"behavior.recorded"}`)}); err != nil {
		t.Fatal(err)
	}
	event.ID = "second"
	if err := PublishKafka(ctx, w, event); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-handled:
		if id != "second" {
			t.Fatal(id)
		}
	case <-ctx.Done():
		t.Fatal("poison record blocked the partition")
	}
	dead := kafka.NewReader(behaviorReaderConfig(brokers, topic+".dead", group+".dead"))
	defer dead.Close()
	msg, err := dead.ReadMessage(ctx)
	if err != nil {
		t.Fatal("quarantine not readable:", err)
	}
	if !strings.Contains(string(msg.Value), `"invalid"`) {
		t.Fatalf("wrong quarantine: %s", msg.Value)
	}
	t.Logf("real Kafka late-topic discovery, same-record retry, commit ordering and quarantine verified; isolated topic=%s", topic)
}

func until(ctx context.Context, fn func() bool) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if fn() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
