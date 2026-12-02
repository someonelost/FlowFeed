package realtime

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestHubBoundsAndCoalescesWithoutPayloadLeakage(t *testing.T) {
	h := New(nil)
	ch, a, err := h.Subscribe(1)
	if err != nil {
		t.Fatal(err)
	}
	_, b, _ := h.Subscribe(1)
	_, c, _ := h.Subscribe(1)
	if _, _, err = h.Subscribe(1); !errors.Is(err, ErrConnectionLimit) {
		t.Fatal("unbounded user connections")
	}
	h.Notify(context.Background(), 2)
	select {
	case <-ch:
		t.Fatal("another user's invalidation leaked")
	default:
	}
	for n := 0; n < 100; n++ {
		h.Notify(context.Background(), 1)
	}
	if len(ch) != 1 {
		t.Fatal("burst did not coalesce")
	}
	a()
	a()
	b()
	c()
	if h.total != 0 {
		t.Fatal("subscription leaked")
	}
}

func TestRedisRealtimeWakeCrossInstanceIntegration(t *testing.T) {
	addr := os.Getenv("FLOWFEED_TEST_REDIS")
	if addr == "" {
		t.Skip("set FLOWFEED_TEST_REDIS for real cross-instance realtime test")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, DialTimeout: time.Second})
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	reader, writer := New(client), New(client)
	go reader.Run(ctx)
	user := time.Now().UnixNano()
	wake, stop, err := reader.Subscribe(user)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("Redis did not wake another API instance")
		case <-tick.C:
			writer.Notify(ctx, user)
		case <-wake:
			return
		}
	}
}
