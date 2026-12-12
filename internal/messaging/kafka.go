package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	dead := KafkaWriter(brokers, topic+".dead")
	dead.AllowAutoTopicCreation = false
	defer dead.Close()
	if err := prepareDeadTopic(ctx, brokers, dead.Topic); err != nil && ctx.Err() == nil {
		slog.Warn("kafka quarantine topic not ready; retries scoped to affected partitions", "topic", dead.Topic, "error", err)
	}
	g, err := kafka.NewConsumerGroup(kafka.ConsumerGroupConfig{
		ID: group, Brokers: brokers, Topics: []string{topic},
		StartOffset: kafka.FirstOffset, WatchPartitionChanges: true, PartitionWatchInterval: time.Second,
	})
	if err != nil {
		return err
	}
	defer g.Close()
	for ctx.Err() == nil {
		generation, err := g.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Error("kafka consumer group", "topic", topic, "error", err)
			pause(ctx, time.Second)
			continue
		}
		for _, assignment := range generation.Assignments[topic] {
			generation.Start(func(lane context.Context) {
				consumePartition(lane, brokers, topic, assignment, h, m, func(next int64) error {
					return generation.CommitOffsets(map[string]map[int]int64{topic: {assignment.ID: next}})
				}, func(ctx context.Context, msg kafka.Message) error {
					return quarantine(ctx, brokers, dead, msg)
				})
			})
		}
	}
	return ctx.Err()
}

// One lane per assigned partition; no later offset is fetched by the lane's
// application loop until the current record is settled and committed.
func consumePartition(ctx context.Context, brokers []string, topic string, assignment kafka.PartitionAssignment, h Handler, m *platform.Metrics, commit func(int64) error, isolate func(context.Context, kafka.Message) error) {
	config := kafka.ReaderConfig{
		Brokers: brokers, Topic: topic, Partition: assignment.ID,
		MinBytes: 1, MaxBytes: 1 << 20, MaxWait: time.Second, QueueCapacity: 32, OffsetOutOfRangeError: true,
	}
	const checkInterval = 10 * time.Second
	client := &kafka.Client{Addr: kafka.TCP(brokers...), Timeout: 3 * time.Second}
	next := assignment.Offset
	var r *kafka.Reader
	closeReader := func() {
		if r != nil {
			_ = r.Close()
			r = nil
		}
	}
	defer closeReader()
	var lastCheck time.Time
	var pending *kafka.Message
	for ctx.Err() == nil {
		// kafka-go can silently advance an old position during initialization
		// and after retention. Check on assignment, periodically, and before
		// accepting any message that jumps ahead of our expected position.
		if time.Since(lastCheck) >= checkInterval || (pending != nil && pending.Offset != next) {
			first, end, err := partitionBounds(ctx, client, topic, assignment.ID)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				slog.Warn("kafka offset bounds unavailable", "topic", topic, "partition", assignment.ID, "error", err)
				if !pause(ctx, time.Second) {
					return
				}
				continue
			}
			if next == kafka.FirstOffset {
				next = first
			}
			if next < first || next > end {
				sample, reason := &m.KafkaOffsetExpired, "expired"
				if next > end {
					sample, reason = &m.KafkaOffsetAhead, "ahead"
				}
				closeReader()
				sample.Add(1)
				defer sample.Add(-1)
				slog.Error("kafka partition offset blocked", "topic", topic, "partition", assignment.ID, "expected_next", next, "first", first, "end_exclusive", end, "reason", reason)
				// Freeze this lane only. Neither advance a commit nor restart
				// this reader at a guessed offset after a confirmed gap.
				<-ctx.Done()
				return
			}
			lastCheck = time.Now()
		}
		if r == nil {
			r = kafka.NewReader(config)
			if err := r.SetOffset(next); err != nil {
				slog.Error("kafka partition assignment", "partition", assignment.ID, "error", err)
				return
			}
		}
		if pending == nil {
			fetchCtx, cancel := context.WithDeadline(ctx, lastCheck.Add(checkInterval))
			msg, err := r.FetchMessage(fetchCtx)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(err, context.DeadlineExceeded) {
					lastCheck = time.Time{}
					continue
				}
				if errors.Is(err, kafka.OffsetOutOfRange) || errors.Is(err, io.EOF) {
					closeReader()
					lastCheck = time.Time{}
				}
				slog.Error("kafka fetch retry", "topic", topic, "partition", assignment.ID, "error", err)
				if !pause(ctx, time.Second) {
					return
				}
				continue
			}
			pending = &msg
			if msg.Offset != next {
				continue
			}
		}
		msg := *pending
		pending = nil
		if msg.Offset < next {
			closeReader()
			lastCheck = time.Time{}
			if !pause(ctx, time.Second) {
				return
			}
			continue
		}
		var e domain.Event
		permanent := json.Unmarshal(msg.Value, &e) != nil || !validBehaviorEvent(e)
		for ctx.Err() == nil {
			eventCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			var err error
			if permanent {
				err = isolate(eventCtx, msg)
			} else {
				err = h.Handle(eventCtx, e)
				m.Events.Add(1)
			}
			cancel()
			if err == nil {
				if permanent {
					slog.Warn("invalid behavior quarantined", "partition", msg.Partition, "offset", msg.Offset)
				}
				break
			}
			if !permanent && errors.Is(err, domain.ErrInvalid) {
				permanent = true
				continue
			}
			m.EventErrors.Add(1)
			slog.Error("kafka record retry", "partition", msg.Partition, "offset", msg.Offset, "quarantine", permanent, "error", err)
			if !pause(ctx, time.Second) {
				return
			}
		}
		for ctx.Err() == nil {
			if err := commit(msg.Offset + 1); err != nil {
				// The coordinator fences obsolete generations; don't fetch later
				// records while this offset is uncommitted.
				slog.Warn("kafka offset commit retry", "partition", msg.Partition, "offset", msg.Offset, "error", err)
				if !pause(ctx, time.Second) {
					return
				}
				continue
			}
			break
		}
		next = msg.Offset + 1
	}
}

func partitionBounds(ctx context.Context, client *kafka.Client, topic string, partition int) (int64, int64, error) {
	res, err := client.ListOffsets(ctx, &kafka.ListOffsetsRequest{Topics: map[string][]kafka.OffsetRequest{
		topic: {kafka.FirstOffsetOf(partition), kafka.LastOffsetOf(partition)},
	}})
	if err != nil {
		return 0, 0, err
	}
	for _, item := range res.Topics[topic] {
		if item.Partition != partition {
			continue
		}
		if item.Error != nil {
			return 0, 0, item.Error
		}
		if item.FirstOffset >= 0 && item.LastOffset >= item.FirstOffset {
			return item.FirstOffset, item.LastOffset, nil
		}
	}
	return 0, 0, fmt.Errorf("Kafka did not return a valid retained offset range")
}

func quarantine(ctx context.Context, brokers []string, w *kafka.Writer, msg kafka.Message) error {
	err := w.WriteMessages(ctx, kafka.Message{Key: msg.Key, Value: msg.Value})
	if errors.Is(err, kafka.UnknownTopicOrPartition) {
		if err = prepareDeadTopic(ctx, brokers, w.Topic); err == nil {
			err = w.WriteMessages(ctx, kafka.Message{Key: msg.Key, Value: msg.Value})
		}
	}
	return err
}

func prepareDeadTopic(ctx context.Context, brokers []string, topic string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client := &kafka.Client{Addr: kafka.TCP(brokers...), Timeout: 3 * time.Second}
	res, err := client.CreateTopics(ctx, &kafka.CreateTopicsRequest{Topics: []kafka.TopicConfig{{Topic: topic, NumPartitions: -1, ReplicationFactor: -1}}})
	if err != nil {
		return err
	}
	if err, ok := res.Errors[topic]; !ok {
		return fmt.Errorf("missing Kafka topic creation result for %s", topic)
	} else if err != nil && !errors.Is(err, kafka.TopicAlreadyExists) {
		return err
	}
	return waitForTopic(ctx, brokers, topic)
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
