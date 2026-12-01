package messaging

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/platform"
)

func TestRabbitUnroutablePublicationIntegration(t *testing.T) {
	url := os.Getenv("FLOWFEED_TEST_RABBIT")
	if url == "" {
		t.Skip("FLOWFEED_TEST_RABBIT not set; real RabbitMQ integration not executed")
	}
	prefix := fmt.Sprintf("flowfeed.test.%d", time.Now().UnixNano())
	topology := rabbitTopology{prefix + ".task", prefix + ".dead", prefix + ".retry", 100 * time.Millisecond}
	p := &RabbitPublisher{url: url, topology: topology}
	defer p.Close()
	if err := p.open(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, ch, err := dialRabbitTopology(url, topology)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		defer ch.Close()
		for _, q := range []string{topology.task, topology.retry, topology.dead} {
			_, _ = ch.QueueDelete(q, false, false, false)
		}
	}()
	// Simulate operator/routing changes after topology declaration. A broker
	// confirm alone is insufficient: unroutable publications are also confirmed.
	if _, err := p.ch.QueueDelete(topology.task, false, false, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := p.Publish(ctx, domain.Event{ID: "unroutable", Type: "test", OccurredAt: time.Now().UnixMilli()})
	if err == nil || !strings.Contains(err.Error(), "unroutable") {
		t.Fatalf("unroutable publish must fail for outbox retry, got %v", err)
	}
}

func TestRabbitRetryAndDeadLetterIntegration(t *testing.T) {
	url := os.Getenv("FLOWFEED_TEST_RABBIT")
	if url == "" {
		t.Skip("FLOWFEED_TEST_RABBIT not set; real RabbitMQ integration not executed")
	}
	prefix := fmt.Sprintf("flowfeed.test.%d", time.Now().UnixNano())
	topology := rabbitTopology{prefix + ".task", prefix + ".dead", prefix + ".retry", 100 * time.Millisecond}
	conn, ch, err := dialRabbitTopology(url, topology)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer ch.Close()
	defer func() {
		for _, q := range []string{topology.task, topology.retry, topology.dead} {
			_, _ = ch.QueueDelete(q, false, false, false)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var calls atomic.Int64
	var attempts atomic.Int64
	success := make(chan struct{}, 1)
	h := handlerFunc(func(_ context.Context, e domain.Event) error {
		if e.ID == "retry" {
			if calls.Add(1) < 2 {
				return fmt.Errorf("temporary failure")
			}
			success <- struct{}{}
			return nil
		}
		attempts.Add(1)
		return fmt.Errorf("persistent failure")
	})
	done := make(chan error, 1)
	go func() { done <- consumeTopology(ctx, url, h, &platform.Metrics{}, topology) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	}()
	p := &RabbitPublisher{url: url, topology: topology}
	defer p.Close()
	if err = p.Publish(ctx, domain.Event{ID: "retry", Type: "test", OccurredAt: time.Now().UnixMilli()}); err != nil {
		t.Fatal("confirmed publish:", err)
	}
	select {
	case <-success:
	case <-ctx.Done():
		t.Fatal("retry not delivered")
	}
	if calls.Load() != 2 {
		t.Fatalf("handler calls=%d", calls.Load())
	}
	if err = p.Publish(ctx, domain.Event{ID: "dead", Type: "test", OccurredAt: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if err = until(ctx, func() bool {
		d, ok, err := ch.Get(topology.dead, true)
		if err != nil || !ok {
			return false
		}
		if d.MessageId != "dead" {
			t.Errorf("wrong dead ID: %s", d.MessageId)
		}
		if headerAttempts(d.Headers) != 5 {
			t.Errorf("dead attempts=%v", d.Headers)
		}
		return true
	}); err != nil {
		t.Fatal("dead letter missing:", err)
	}
	if attempts.Load() != 5 {
		t.Fatalf("failure attempts=%d", attempts.Load())
	}
	t.Log("real confirmed publish, manual ACK, TTL retry and bounded DLQ verified on isolated queues")
}
