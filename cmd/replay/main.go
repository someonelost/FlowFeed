// Command replay moves a bounded number of dead tasks back to the task queue.
// Run only after diagnosing/fixing the cause. Effects remain consumer-idempotent.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"flowfeed/internal/messaging"
	"flowfeed/internal/platform"
	amqp "github.com/rabbitmq/amqp091-go"
)

func main() {
	n := flag.Int("n", 1, "maximum dead messages to replay (1..100)")
	flag.Parse()
	if *n < 1 || *n > 100 {
		fmt.Fprintln(os.Stderr, "n must be 1..100")
		os.Exit(2)
	}
	cfg, err := platform.Load()
	check(err)
	conn, err := amqp.DialConfig(cfg.RabbitURL, amqp.Config{Heartbeat: 10 * time.Second, Dial: amqp.DefaultDial(5 * time.Second)})
	check(err)
	defer conn.Close()
	ch, err := conn.Channel()
	check(err)
	defer ch.Close()
	check(ch.Confirm(false))
	conf := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	for i := 0; i < *n; i++ {
		d, ok, err := ch.Get(messaging.DeadQueue, false)
		check(err)
		if !ok {
			fmt.Printf("Replay complete: %d message(s)\n", i)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = ch.PublishWithContext(ctx, "", messaging.TaskQueue, false, false, amqp.Publishing{ContentType: d.ContentType, DeliveryMode: amqp.Persistent, MessageId: d.MessageId, Headers: amqp.Table{"attempts": int32(0)}, Body: d.Body})
		if err == nil {
			select {
			case c, ok := <-conf:
				if !ok || !c.Ack {
					err = fmt.Errorf("replay not confirmed")
				}
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		cancel()
		if err != nil {
			_ = d.Nack(false, true)
			check(err)
		}
		check(d.Ack(false))
		fmt.Printf("Replayed %s\n", d.MessageId)
	}
}
func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
