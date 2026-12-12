package messaging

import (
	"context"
	"fmt"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ReplayDead requeues a bounded number of dead tasks without acknowledging the
// source until the target publication was both routed and confirmed. Event IDs
// and bodies remain unchanged, so normal consumer idempotency still applies.
func ReplayDead(ctx context.Context, url string, limit int) (int, error) {
	if limit < 1 || limit > 100 {
		return 0, fmt.Errorf("replay limit must be 1..100")
	}
	setup, cancelSetup := context.WithTimeout(ctx, 5*time.Second)
	_, ch, raw, err := openRabbit(setup, url, defaultRabbitTopology(), (&net.Dialer{}).DialContext)
	cancelSetup()
	if err != nil {
		return 0, err
	}
	defer raw.Close()
	confirms := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	returns := ch.NotifyReturn(make(chan amqp.Return, 1))
	for i := 0; i < limit; i++ {
		one, cancel := context.WithTimeout(ctx, 5*time.Second)
		var ok bool
		err := rabbitOperation(one, raw, func() error {
			var err error
			ok, err = replayOne(one, ch, DeadQueue, TaskQueue, confirms, returns)
			return err
		})
		if err != nil {
			err = rabbitFailure(one, "replay (outcome unconfirmed)", err)
		}
		cancel()
		if err != nil {
			return i, err
		}
		if !ok {
			return i, nil
		}
	}
	return limit, nil
}

func replayOne(ctx context.Context, ch *amqp.Channel, source, target string, confirms <-chan amqp.Confirmation, returns <-chan amqp.Return) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	d, ok, err := ch.Get(source, false)
	if err != nil || !ok {
		return false, err
	}
	headers := amqp.Table{}
	for k, v := range d.Headers {
		headers[k] = v
	}
	headers["attempts"] = int32(0)
	err = ch.PublishWithContext(ctx, "", target, true, false, amqp.Publishing{ContentType: d.ContentType, DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Headers: headers, Timestamp: d.Timestamp, Body: d.Body})
	if err == nil {
		select {
		case c, open := <-confirms:
			if !open || !c.Ack {
				err = fmt.Errorf("replay not confirmed")
			}
			// Rabbit sends basic.return before the corresponding confirm. The
			// buffered notification therefore distinguishes unroutable ACKs.
			select {
			case returned := <-returns:
				err = fmt.Errorf("replay unroutable: %s", returned.ReplyText)
			default:
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil {
		if nackErr := d.Nack(false, true); nackErr != nil {
			return false, fmt.Errorf("%w; source requeue: %v", err, nackErr)
		}
		return false, err
	}
	if err = d.Ack(false); err != nil {
		return false, err
	}
	return true, nil
}
