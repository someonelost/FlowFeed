package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/platform"
	"github.com/segmentio/kafka-go"
)

func KafkaWriter(brokers []string, topic string) *kafka.Writer {
	return &kafka.Writer{Addr: kafka.TCP(brokers...), Topic: topic, Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll, AllowAutoTopicCreation: true, BatchTimeout: 20 * time.Millisecond, WriteTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}
}
func PublishKafka(ctx context.Context, w *kafka.Writer, e domain.Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return w.WriteMessages(ctx, kafka.Message{Key: []byte(strconv.FormatInt(e.Data.VideoID, 10)), Value: b, Time: time.UnixMilli(e.OccurredAt)})
}
func RunConsumer(ctx context.Context, brokers []string, topic string, h Handler, m *platform.Metrics) error {
	return runConsumerGroup(ctx, brokers, topic, "flowfeed.heat.v1", h, m)
}

func behaviorReaderConfig(brokers []string, topic, group string) kafka.ReaderConfig {
	return kafka.ReaderConfig{
		Brokers: brokers, Topic: topic, GroupID: group,
		MinBytes: 1, MaxBytes: 1 << 20, CommitInterval: 0,
		StartOffset: kafka.FirstOffset, MaxWait: time.Second,
		// A consumer may join before the producer auto-creates its topic. Without
		// watching, the group can remain healthy with an empty assignment forever.
		WatchPartitionChanges: true, PartitionWatchInterval: time.Second,
		ErrorLogger: kafka.LoggerFunc(func(format string, args ...interface{}) {
			slog.Error("kafka reader", "detail", fmt.Sprintf(format, args...))
		}),
	}
}

func runConsumerGroup(ctx context.Context, brokers []string, topic, group string, h Handler, m *platform.Metrics) error {
	if m == nil {
		m = &platform.Metrics{}
	}
	// Metadata may auto-create the topic asynchronously. Joining before its
	// partitions are visible can yield an empty assignment that the Kafka client
	// keeps even after the topic appears. Establish visibility before joining.
	if err := waitForTopic(ctx, brokers, topic); err != nil {
		return err
	}
	r := kafka.NewReader(behaviorReaderConfig(brokers, topic, group))
	defer r.Close()
	dead := KafkaWriter(brokers, topic+".dead")
	defer dead.Close()
	for {
		msg, err := r.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Error("kafka fetch retry", "topic", topic, "error", err)
			if !pause(ctx, time.Second) {
				return ctx.Err()
			}
			continue
		}
		var e domain.Event
		if err = json.Unmarshal(msg.Value, &e); err != nil || !validBehaviorEvent(e) {
			slog.Error("invalid behavior quarantined", "partition", msg.Partition, "offset", msg.Offset)
			if err = quarantine(ctx, brokers, dead, msg); err != nil {
				return fmt.Errorf("quarantine: %w", err)
			}
			if err = r.CommitMessages(ctx, msg); err != nil {
				return err
			}
			continue
		}
		// Preserve order within this reader: retry the same record until durable DB
		// processing succeeds, then commit. A later record cannot skip a failed one.
		for {
			eventCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = h.Handle(eventCtx, e)
			cancel()
			m.Events.Add(1)
			if err == nil {
				break
			}
			if errors.Is(err, domain.ErrInvalid) {
				// Permanent input errors must not pin an entire partition. Preserve
				// the original record in quarantine before committing its offset.
				if qerr := quarantine(ctx, brokers, dead, msg); qerr != nil {
					return fmt.Errorf("quarantine: %w", qerr)
				}
				slog.Error("invalid behavior quarantined", "event", e.ID, "error", err)
				break
			}
			m.EventErrors.Add(1)
			slog.Error("behavior retry", "event", e.ID, "error", err)
			if !pause(ctx, time.Second) {
				return ctx.Err()
			}
		}
		if err = r.CommitMessages(ctx, msg); err != nil {
			return err
		}
	}
}

func quarantine(ctx context.Context, brokers []string, w *kafka.Writer, msg kafka.Message) error {
	if err := waitForTopic(ctx, brokers, w.Topic); err != nil {
		return err
	}
	return w.WriteMessages(ctx, kafka.Message{Key: msg.Key, Value: msg.Value})
}

func waitForTopic(ctx context.Context, brokers []string, topic string) error {
	dialer := &kafka.Dialer{Timeout: 2 * time.Second}
	for ctx.Err() == nil {
		for _, broker := range brokers {
			conn, err := dialer.DialContext(ctx, "tcp", broker)
			if err != nil {
				continue
			}
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			partitions, err := conn.ReadPartitions(topic)
			_ = conn.Close()
			if err == nil && len(partitions) > 0 {
				return nil
			}
		}
		if !pause(ctx, time.Second) {
			break
		}
	}
	return ctx.Err()
}

func validBehaviorEvent(e domain.Event) bool {
	if e.ID == "" || len(e.ID) > 192 || e.Type != "behavior.recorded" || e.OccurredAt <= 0 || e.Data.VideoID <= 0 || e.Data.ActorID <= 0 || (e.Data.Delta != 1 && e.Data.Delta != -1) {
		return false
	}
	switch e.Data.Kind {
	case "impression", "view", "like", "favorite", "comment":
		return e.Data.Duration == 0
	case "watch":
		return e.Data.Duration >= 0 && e.Data.Duration <= 300000
	default:
		return false
	}
}
