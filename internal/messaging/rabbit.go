package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/platform"
	amqp "github.com/rabbitmq/amqp091-go"
)

const TaskQueue = "flowfeed.tasks.v1"
const DeadQueue = "flowfeed.tasks.dead.v1"
const RetryQueue = "flowfeed.tasks.retry.v1"

type Handler interface {
	Handle(context.Context, domain.Event) error
}

type rabbitTopology struct {
	task, dead, retry string
	retryTTL          time.Duration
}

func defaultRabbitTopology() rabbitTopology {
	return rabbitTopology{TaskQueue, DeadQueue, RetryQueue, 5 * time.Second}
}

func dialRabbit(url string) (*amqp.Connection, *amqp.Channel, error) {
	return dialRabbitTopology(url, defaultRabbitTopology())
}

func dialRabbitTopology(url string, topology rabbitTopology) (*amqp.Connection, *amqp.Channel, error) {
	conn, err := amqp.DialConfig(url, amqp.Config{Heartbeat: 10 * time.Second, Dial: amqp.DefaultDial(5 * time.Second)})
	if err != nil {
		return nil, nil, err
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	for _, q := range []struct {
		name string
		args amqp.Table
	}{{topology.dead, nil}, {topology.retry, amqp.Table{"x-message-ttl": int32(topology.retryTTL.Milliseconds()), "x-dead-letter-exchange": "", "x-dead-letter-routing-key": topology.task}}, {topology.task, nil}} {
		if _, err = ch.QueueDeclare(q.name, true, false, false, false, q.args); err != nil {
			ch.Close()
			conn.Close()
			return nil, nil, err
		}
	}
	if err = ch.Confirm(false); err != nil {
		ch.Close()
		conn.Close()
		return nil, nil, err
	}
	return conn, ch, nil
}

type RabbitPublisher struct {
	url      string
	conn     *amqp.Connection
	ch       *amqp.Channel
	confirms <-chan amqp.Confirmation
	returns  <-chan amqp.Return
	topology rabbitTopology
}

func NewRabbitPublisher(url string) *RabbitPublisher {
	return &RabbitPublisher{url: url, topology: defaultRabbitTopology()}
}
func (p *RabbitPublisher) Close() {
	if p.ch != nil {
		_ = p.ch.Close()
	}
	if p.conn != nil {
		_ = p.conn.Close()
	}
	p.ch = nil
	p.conn = nil
	p.confirms = nil
	p.returns = nil
}
func (p *RabbitPublisher) open() error {
	if p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.Close()
	c, ch, err := dialRabbitTopology(p.url, p.topology)
	if err != nil {
		return err
	}
	p.conn, p.ch = c, ch
	p.confirms = ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
	return nil
}
func (p *RabbitPublisher) Publish(ctx context.Context, e domain.Event) error {
	if err := p.open(); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err = p.ch.PublishWithContext(ctx, "", p.topology.task, true, false, amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: e.ID, Timestamp: time.UnixMilli(e.OccurredAt), Body: b}); err != nil {
		p.Close()
		return err
	}
	select {
	case c, ok := <-p.confirms:
		if !ok || !c.Ack {
			p.Close()
			return fmt.Errorf("rabbit publish unconfirmed")
		}
		// basic.return precedes its publisher confirmation on the channel. A
		// broker can ACK an unroutable publication; it must not ACK the outbox.
		select {
		case returned := <-p.returns:
			p.Close()
			return fmt.Errorf("rabbit unroutable: %s", returned.ReplyText)
		default:
		}
		return nil
	case <-ctx.Done():
		p.Close()
		return ctx.Err()
	}
}

func RunWorker(ctx context.Context, url string, h Handler, m *platform.Metrics) error {
	for ctx.Err() == nil {
		if err := consume(ctx, url, h, m); err != nil && ctx.Err() == nil {
			slog.Error("worker reconnect", "error", err)
			if !pause(ctx, 2*time.Second) {
				break
			}
		}
	}
	return ctx.Err()
}
func consume(ctx context.Context, url string, h Handler, m *platform.Metrics) error {
	return consumeTopology(ctx, url, h, m, defaultRabbitTopology())
}

func consumeTopology(ctx context.Context, url string, h Handler, m *platform.Metrics, topology rabbitTopology) error {
	if m == nil {
		m = &platform.Metrics{}
	}
	c, ch, err := dialRabbitTopology(url, topology)
	if err != nil {
		return err
	}
	defer c.Close()
	defer ch.Close()
	if err = ch.Qos(16, 0, false); err != nil {
		return err
	}
	conf := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	returned := ch.NotifyReturn(make(chan amqp.Return, 1))
	messages, err := ch.Consume(topology.task, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case d, ok := <-messages:
			if !ok {
				return fmt.Errorf("rabbit delivery channel closed")
			}
			var e domain.Event
			if err = json.Unmarshal(d.Body, &e); err != nil || e.ID == "" {
				err = fmt.Errorf("invalid task JSON")
			} else {
				taskCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				err = h.Handle(taskCtx, e)
				cancel()
			}
			m.Tasks.Add(1)
			if err == nil {
				if err = d.Ack(false); err != nil {
					return err
				}
				continue
			}
			m.TaskErrors.Add(1)
			attempts := headerAttempts(d.Headers) + 1
			queue := topology.retry
			if attempts >= 5 {
				queue = topology.dead
			}
			slog.Error("task failed", "event", e.ID, "attempt", attempts, "target", queue, "error", err)
			pubctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = ch.PublishWithContext(pubctx, "", queue, true, false, amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Headers: amqp.Table{"attempts": int32(attempts)}, Body: d.Body})
			if err == nil {
				select {
				case ack, ok := <-conf:
					if !ok || !ack.Ack {
						err = fmt.Errorf("retry publish unconfirmed")
					}
					select {
					case r := <-returned:
						err = fmt.Errorf("retry unroutable: %s", r.ReplyText)
					default:
					}
				case <-pubctx.Done():
					err = pubctx.Err()
				}
			}
			cancel()
			if err != nil {
				_ = d.Nack(false, true)
				return err
			}
			if err = d.Ack(false); err != nil {
				return err
			}
		}
	}
}
func headerAttempts(h amqp.Table) int {
	switch n := h["attempts"].(type) {
	case int32:
		return int(n)
	case int64:
		return int(n)
	case int:
		return n
	}
	return 0
}
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
