package messaging

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestReplayUnroutableRetainsDeadMessageIntegration(t *testing.T) {
	url := os.Getenv("FLOWFEED_TEST_RABBIT")
	if url == "" {
		t.Skip("FLOWFEED_TEST_RABBIT not set; real RabbitMQ replay integration not executed")
	}
	prefix := fmt.Sprintf("flowfeed.test.replay.%d", time.Now().UnixNano())
	topology := rabbitTopology{prefix + ".task", prefix + ".dead", prefix + ".retry", time.Second}
	c, ch, err := dialRabbitTopology(url, topology)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer ch.Close()
	defer func() {
		for _, q := range []string{topology.task, topology.dead, topology.retry} {
			_, _ = ch.QueueDelete(q, false, false, false)
		}
	}()
	conf := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	returns := ch.NotifyReturn(make(chan amqp.Return, 1))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	original := []byte(`{"id":"retain-me","type":"video.published"}`)
	if err = ch.PublishWithContext(ctx, "", topology.dead, true, false, amqp.Publishing{Body: original, MessageId: "retain-me", DeliveryMode: amqp.Persistent, Headers: amqp.Table{"attempts": int32(5)}}); err != nil {
		t.Fatal(err)
	}
	select {
	case ack := <-conf:
		if !ack.Ack {
			t.Fatal("seed unconfirmed")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err = ch.QueueDelete(topology.task, false, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err = replayOne(ctx, ch, topology.dead, topology.task, conf, returns); err == nil || !strings.Contains(err.Error(), "unroutable") {
		t.Fatalf("missing unroutable failure: %v", err)
	}
	d, ok, err := ch.Get(topology.dead, false)
	if err != nil || !ok || string(d.Body) != string(original) || d.MessageId != "retain-me" {
		t.Fatalf("dead source lost: ok=%v err=%v body=%s", ok, err, d.Body)
	}
	if err = d.Nack(false, true); err != nil {
		t.Fatal(err)
	}
	if _, err = ch.QueueDeclare(topology.task, true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err = replayOne(ctx, ch, topology.dead, topology.task, conf, returns); err != nil || !ok {
		t.Fatal(ok, err)
	}
	d, ok, err = ch.Get(topology.task, true)
	if err != nil || !ok || string(d.Body) != string(original) || d.MessageId != "retain-me" || headerAttempts(d.Headers) != 0 {
		t.Fatalf("bad replay: %#v ok=%v err=%v", d, ok, err)
	}
	if _, ok, err = ch.Get(topology.dead, true); err != nil || ok {
		t.Fatalf("successful replay not ACKed: %v %v", ok, err)
	}
}
