package feed

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFlightsCoalescesAndWaitersCanCancel(t *testing.T) {
	var g flights
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = g.Do(context.Background(), "key", func() ([]byte, error) { calls.Add(1); close(started); <-release; return []byte("same"), nil })
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Do(ctx, "key", func() ([]byte, error) { calls.Add(1); return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter did not cancel: %v", err)
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate leader")
	}
}
func TestMemoryCacheCopiesAndExpires(t *testing.T) {
	c := NewMemoryCache()
	now := time.Unix(1, 0)
	c.now = func() time.Time { return now }
	input := []byte("valid")
	_ = c.Set(context.Background(), "x", input, time.Second)
	input[0] = 'X'
	got, _ := c.GetMany(context.Background(), []string{"x"})
	if string(got["x"]) != "valid" {
		t.Fatal("input alias")
	}
	got["x"][0] = 'X'
	again, _ := c.GetMany(context.Background(), []string{"x"})
	if string(again["x"]) != "valid" {
		t.Fatal("output alias")
	}
	now = now.Add(time.Second)
	expired, _ := c.GetMany(context.Background(), []string{"x"})
	if len(expired) != 0 {
		t.Fatal("expired item returned")
	}
}

func TestCancelledFlightDoesNotStartWork(t *testing.T) {
	var g flights
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	_, err := g.Do(ctx, "cancelled", func() ([]byte, error) { called = true; return nil, nil })
	if !errors.Is(err, context.Canceled) || called {
		t.Fatalf("cancelled request started work: called=%v err=%v", called, err)
	}
}
