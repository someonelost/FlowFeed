package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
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
	dead := kafka.NewReader(kafka.ReaderConfig{Brokers: brokers, Topic: topic + ".dead", GroupID: group + ".dead", StartOffset: kafka.FirstOffset, MinBytes: 1, MaxBytes: 1 << 20})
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

func TestKafkaFailedPartitionCannotBlockOtherPartitionsIntegration(t *testing.T) {
	raw := os.Getenv("FLOWFEED_TEST_KAFKA")
	if raw == "" {
		t.Skip("set FLOWFEED_TEST_KAFKA")
	}
	brokers := strings.Split(raw, ",")
	topic := fmt.Sprintf("flowfeed.test.partitions.%d", time.Now().UnixNano())
	group := topic + ".group"
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	client := &kafka.Client{Addr: kafka.TCP(brokers...), Timeout: 5 * time.Second}
	resp, err := client.CreateTopics(ctx, &kafka.CreateTopicsRequest{Topics: []kafka.TopicConfig{{Topic: topic, NumPartitions: 3, ReplicationFactor: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if e := resp.Errors[topic]; e != nil {
		t.Fatal(e)
	}
	writer := KafkaWriter(brokers, topic)
	writer.Balancer = kafka.BalancerFunc(func(m kafka.Message, _ ...int) int { n, _ := strconv.Atoi(string(m.Key)); return n })
	defer writer.Close()
	blocked := make(chan struct{})
	var first atomic.Bool
	var later atomic.Bool
	handled := make(chan string, 8)
	h := handlerFunc(func(_ context.Context, e domain.Event) error {
		if e.ID == "bad" {
			if first.CompareAndSwap(false, true) {
				close(blocked)
			}
			return errors.New("partition-local recurring failure")
		}
		if e.ID == "after-bad" {
			later.Store(true)
		}
		handled <- e.ID
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- runConsumerGroup(ctx, brokers, topic, group, h, nil) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("consumer did not stop")
		}
	})
	for _, row := range []struct{ partition, id string }{{"0", "bad"}, {"0", "after-bad"}, {"1", "good-one"}, {"2", "good-two"}} {
		e := domain.Event{ID: row.id, Type: "behavior.recorded", Target: "kafka", OccurredAt: time.Now().UnixMilli(), Data: domain.EventData{ActorID: 1, VideoID: 1, Kind: "view", Delta: 1}}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if err = writer.WriteMessages(ctx, kafka.Message{Key: []byte(row.partition), Value: b}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("failing record was not processed")
	}
	for i := 0; i < 2; i++ {
		select {
		case got := <-handled:
			if got != "good-one" && got != "good-two" {
				t.Fatal(got)
			}
		case <-ctx.Done():
			t.Fatal("healthy partitions stalled")
		}
	}
	err = until(ctx, func() bool {
		res, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{GroupID: group, Topics: map[string][]int{topic: {0, 1, 2}}})
		if err != nil {
			return false
		}
		offsets := map[int]int64{}
		for _, p := range res.Topics[topic] {
			offsets[p.Partition] = p.CommittedOffset
		}
		return offsets[0] <= 0 && offsets[1] == 1 && offsets[2] == 1
	})
	if err != nil || later.Load() {
		t.Fatalf("failed partition was skipped or healthy offsets did not commit: %v", err)
	}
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

func TestKafkaOffsetOutsideRangeIntegration(t *testing.T) {
	raw := os.Getenv("FLOWFEED_TEST_KAFKA")
	if raw == "" {
		t.Skip("set FLOWFEED_TEST_KAFKA")
	}
	brokers := strings.Split(raw, ",")
	for _, scenario := range []string{"ahead", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			container := os.Getenv("FLOWFEED_TEST_KAFKA_RETENTION_CONTAINER")
			if scenario == "expired" && container == "" {
				t.Skip("no local isolated Kafka retention fixture executor configured")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			topic := fmt.Sprintf("flowfeed.test.offset.%d", time.Now().UnixNano())
			group := topic + ".group"
			client := &kafka.Client{Addr: kafka.TCP(brokers...), Timeout: 4 * time.Second}
			resp, err := client.CreateTopics(ctx, &kafka.CreateTopicsRequest{Topics: []kafka.TopicConfig{{Topic: topic, NumPartitions: 2, ReplicationFactor: 1}}})
			if err != nil {
				t.Fatal(err)
			}
			if err = resp.Errors[topic]; err != nil {
				t.Fatal(err)
			}
			writer := KafkaWriter(brokers, topic)
			defer writer.Close()
			writer.Balancer = kafka.BalancerFunc(func(m kafka.Message, _ ...int) int { n, _ := strconv.Atoi(string(m.Key)); return n })
			for i := 0; i < 4; i++ {
				partition := 0
				if i == 3 {
					partition = 1
				}
				e := domain.Event{ID: fmt.Sprintf("partition-%d-event-%d", partition, i), Type: "behavior.recorded", Target: "kafka", OccurredAt: time.Now().UnixMilli(), Data: domain.EventData{VideoID: 1, ActorID: 1, Kind: "view", Delta: 1}}
				raw, _ := json.Marshal(e)
				if err := writer.WriteMessages(ctx, kafka.Message{Key: []byte(strconv.Itoa(partition)), Value: raw}); err != nil {
					t.Fatal(err)
				}
			}
			_, end, err := partitionBounds(ctx, client, topic, 0)
			if err != nil || end != 3 {
				t.Fatalf("unexpected fixture end: %d %v", end, err)
			}
			bad := end + 20
			if scenario == "expired" {
				// Only the freshly created test topic is eligible; there is no
				// truncation call in the production consumer.
				cmd := exec.CommandContext(ctx, "docker", "exec", "-i", container, "sh", "-c", `file=$(mktemp); trap 'rm -f "$file"' EXIT; cat > "$file"; /opt/kafka/bin/kafka-delete-records.sh --bootstrap-server localhost:9092 --offset-json-file "$file"`)
				cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"partitions":[{"topic":%q,"partition":0,"offset":2}],"version":1}`, topic))
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("fixture truncation: %v %s", err, out)
				}
				first, end, err := partitionBounds(ctx, client, topic, 0)
				if err != nil || first != 2 || end != 3 {
					t.Fatalf("unexpected retained fixture range [%d,%d): %v", first, end, err)
				}
				bad = 0
			}
			// A fresh broker may still be electing the coordinator for its
			// first offsets topic. Only retry the identical fixture write.
			setup, stopSetup := context.WithTimeout(ctx, 5*time.Second)
			defer stopSetup()
			err = until(setup, func() bool {
				offsets, commitErr := client.OffsetCommit(setup, &kafka.OffsetCommitRequest{
					GroupID: group, GenerationID: -1, Topics: map[string][]kafka.OffsetCommit{topic: {{Partition: 0, Offset: bad}}},
				})
				if commitErr == nil {
					if len(offsets.Topics[topic]) != 1 {
						t.Fatalf("set test offset: unexpected partitions %+v", offsets)
					}
					commitErr = offsets.Topics[topic][0].Error
				}
				if errors.Is(commitErr, kafka.NotCoordinatorForGroup) || errors.Is(commitErr, kafka.GroupCoordinatorNotAvailable) || errors.Is(commitErr, kafka.GroupLoadInProgress) {
					return false
				}
				if commitErr != nil {
					t.Fatalf("set test offset: %v", commitErr)
				}
				return true
			})
			if err != nil {
				t.Fatalf("test coordinator not ready: %v", err)
			}
			metrics := &platform.Metrics{}
			var unexpected atomic.Int64
			h := handlerFunc(func(_ context.Context, e domain.Event) error {
				if !strings.HasPrefix(e.ID, "partition-1-") {
					unexpected.Add(1)
				}
				return nil
			})
			done := make(chan error, 1)
			go func() { done <- runConsumerGroup(ctx, brokers, topic, group, h, metrics) }()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(7 * time.Second):
					t.Error("consumer did not stop")
				}
			})
			err = until(ctx, func() bool {
				blocked := metrics.KafkaOffsetAhead.Load()
				if scenario == "expired" {
					blocked = metrics.KafkaOffsetExpired.Load()
				}
				if blocked != 1 {
					return false
				}
				res, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{GroupID: group, Topics: map[string][]int{topic: {0, 1}}})
				if err != nil {
					return false
				}
				got := map[int]int64{}
				for _, p := range res.Topics[topic] {
					got[p.Partition] = p.CommittedOffset
				}
				return len(got) == 2 && got[0] == bad && got[1] == 1
			})
			if err != nil || unexpected.Load() != 0 {
				t.Fatalf("invalid partition processed, wrong offset committed, or healthy lane blocked: %v", err)
			}
		})
	}
}
