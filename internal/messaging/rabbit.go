package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"strata/internal/domain"
	"strata/internal/platform"
)

const TaskQueue = "strata.tasks.v1"
const DeadQueue = "strata.tasks.dead.v1"
const RetryQueue = "strata.tasks.retry.v1"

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

func dialRabbitTopology(url string, topology rabbitTopology) (*amqp.Connection, *amqp.Channel, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, ch, _, err := openRabbit(ctx, url, topology, (&net.Dialer{}).DialContext)
	return conn, ch, err
}

type rabbitDial func(context.Context, string, string) (net.Conn, error)

// A socket close interrupts AMQP RPCs as well as synchronous writes. The
// driver's PublishWithContext alone does not bound either operation.
func openRabbit(ctx context.Context, url string, topology rabbitTopology, dial rabbitDial) (_ *amqp.Connection, _ *amqp.Channel, _ net.Conn, err error) {
	if err := platform.ValidateRabbitURL(url); err != nil {
		return nil, nil, nil, err
	}
	var raw net.Conn
	var stop func() bool
	defer func() {
		if stop != nil {
			stop()
		}
		if err != nil && raw != nil {
			_ = raw.Close()
		}
	}()
	conn, err := amqp.DialConfig(url, amqp.Config{Heartbeat: 10 * time.Second, Dial: func(network, address string) (net.Conn, error) {
		socket, e := dial(ctx, network, address)
		if e != nil {
			return nil, e
		}
		raw = socket
		stop = context.AfterFunc(ctx, func() { _ = socket.Close() })
		return socket, nil
	}})
	if err != nil {
		return nil, nil, nil, rabbitFailure(ctx, "connect or handshake", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		return nil, nil, nil, rabbitFailure(ctx, "open channel", err)
	}
	for _, q := range []struct {
		name string
		args amqp.Table
	}{{topology.dead, nil}, {topology.retry, amqp.Table{"x-message-ttl": int32(topology.retryTTL.Milliseconds()), "x-dead-letter-exchange": "", "x-dead-letter-routing-key": topology.task}}, {topology.task, nil}} {
		if _, err = ch.QueueDeclare(q.name, true, false, false, false, q.args); err != nil {
			return nil, nil, nil, rabbitFailure(ctx, "declare topology", err)
		}
	}
	if err = ch.Confirm(false); err != nil {
		return nil, nil, nil, rabbitFailure(ctx, "enable confirms", err)
	}
	if !stop() || ctx.Err() != nil {
		return nil, nil, nil, rabbitFailure(ctx, "open channel", ctx.Err())
	}
	return conn, ch, raw, nil
}

// Categorize before the error reaches reconnect logs or Outbox persistence.
// Broker-provided messages and config parse errors may contain credentials.
func rabbitFailure(ctx context.Context, phase string, err error) error {
	if cause := ctx.Err(); cause != nil {
		return fmt.Errorf("rabbit %s: %w", phase, cause)
	}
	var broker *amqp.Error
	var network net.Error
	if errors.As(err, &broker) {
		return fmt.Errorf("rabbit %s: broker code %d", phase, broker.Code)
	}
	if errors.As(err, &network) && network.Timeout() {
		return fmt.Errorf("rabbit %s: %w", phase, context.DeadlineExceeded)
	}
	return fmt.Errorf("rabbit %s failed", phase)
}

func rabbitOperation(ctx context.Context, raw net.Conn, action func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	err := action()
	if !stop() || ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type RabbitPublisher struct {
	url      string
	ch       *amqp.Channel
	confirms <-chan amqp.Confirmation
	returns  <-chan amqp.Return
	topology rabbitTopology
	raw      net.Conn
	dial     rabbitDial
}

func NewRabbitPublisher(url string) *RabbitPublisher {
	return &RabbitPublisher{url: url, topology: defaultRabbitTopology()}
}
func (p *RabbitPublisher) Close() {
	if p.raw != nil {
		_ = p.raw.Close()
	}
	p.raw = nil
	p.ch = nil
	p.confirms = nil
	p.returns = nil
}
func (p *RabbitPublisher) open() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.openContext(ctx)
}

func (p *RabbitPublisher) openContext(ctx context.Context) error {
	if p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.Close()
	dial := p.dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	_, ch, raw, err := openRabbit(ctx, p.url, p.topology, dial)
	if err != nil {
		return err
	}
	p.ch, p.raw = ch, raw
	p.confirms = ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
	return nil
}
func (p *RabbitPublisher) Publish(ctx context.Context, e domain.Event) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.openContext(ctx); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	err = rabbitOperation(ctx, p.raw, func() error {
		return publishRabbit(ctx, p.ch, p.topology.task, amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: e.ID, Timestamp: time.UnixMilli(e.OccurredAt), Body: b}, p.confirms, p.returns)
	})
	if err != nil {
		p.Close()
		if errors.Is(err, errRabbitUnroutable) {
			return errRabbitUnroutable
		}
		return rabbitFailure(ctx, "publish (outcome unconfirmed)", err)
	}
	return nil
}

var errRabbitUnroutable = errors.New("rabbit unroutable")

func publishRabbit(ctx context.Context, ch *amqp.Channel, queue string, msg amqp.Publishing, confirms <-chan amqp.Confirmation, returns <-chan amqp.Return) error {
	if err := ch.Publish("", queue, true, false, msg); err != nil {
		return err
	}
	select {
	case c, ok := <-confirms:
		if !ok || !c.Ack {
			return fmt.Errorf("rabbit publish unconfirmed")
		}
		// basic.return precedes its publisher confirmation on the channel. A
		// broker can ACK an unroutable publication; it must not ACK the outbox.
		select {
		case <-returns:
			return errRabbitUnroutable
		default:
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func RunWorker(ctx context.Context, url string, h Handler, m *platform.Metrics) error {
	if err := platform.ValidateRabbitURL(url); err != nil {
		return err
	}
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
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, ch, raw, err := openRabbit(setup, url, topology, (&net.Dialer{}).DialContext)
	if err != nil {
		return err
	}
	defer raw.Close()
	conf := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	returned := ch.NotifyReturn(make(chan amqp.Return, 1))
	var messages <-chan amqp.Delivery
	err = rabbitOperation(setup, raw, func() error {
		if err := ch.Qos(16, 0, false); err != nil {
			return err
		}
		var err error
		messages, err = ch.Consume(topology.task, "", false, false, false, false, nil)
		return err
	})
	if err != nil {
		return rabbitFailure(setup, "subscribe", err)
	}
	cancel()
	ackDelivery := func(d amqp.Delivery) error {
		ackCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := rabbitOperation(ackCtx, raw, func() error { return d.Ack(false) }); err != nil {
			return rabbitFailure(ackCtx, "acknowledge delivery", err)
		}
		return nil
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
				m.ObserveTaskCompletion(e.Type, e.OccurredAt, time.Now())
				if err = ackDelivery(d); err != nil {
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
			err = rabbitOperation(pubctx, raw, func() error {
				return publishRabbit(pubctx, ch, queue, amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Headers: amqp.Table{"attempts": int32(attempts)}, Body: d.Body}, conf, returned)
			})
			if err != nil {
				err = rabbitFailure(pubctx, "retry publish (outcome unconfirmed)", err)
			}
			cancel()
			if err != nil {
				// Closing the transport requeues the original unacked delivery.
				return err
			}
			if err = ackDelivery(d); err != nil {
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
