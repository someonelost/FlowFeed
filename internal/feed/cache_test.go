package feed

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"flowfeed/internal/domain"
)

func TestPageCacheBudgetOnlyChargesCacheIO(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read := New(nil, NewMemoryCache(), Config{}).read()
		budget := read.remaining
		wait := func(ctx context.Context) error {
			select {
			case <-time.After(3 * budget / 4):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := read.tryCache(t.Context(), wait); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second) // An unrelated source read between cache operations.
		start := time.Now()
		err := read.tryCache(t.Context(), wait)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != budget/4 || read.cacheAvailable() {
			t.Fatalf("second cache call: elapsed=%v err=%v remaining=%v", time.Since(start), err, read.remaining)
		}
	})
}

type failingPageCache struct {
	Cache
	calls int
	stall bool
}

func (c *failingPageCache) GetMany(ctx context.Context, keys []string) (map[string][]byte, error) {
	c.calls++
	if c.stall {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil, errors.New("offline")
}

func (c *failingPageCache) Set(context.Context, string, []byte, time.Duration) error {
	c.calls++
	return errors.New("offline")
}

func TestDiscoverCacheTimeoutPreservesViewerAndRecovery(t *testing.T) {
	repo, engine, _ := discoveryFixture()
	delete(repo.videos, 1)
	cache := &failingPageCache{stall: true}
	engine.cache = cache
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	page, err := engine.Discover(ctx, 9, "", 12)
	if err != nil || ctx.Err() != nil || cache.calls != 1 || len(page.Items) != 2 ||
		page.Items[0].Video.ID != 2 || !page.Items[0].Reaction.Liked {
		t.Fatalf("calls=%d ctx=%v page=%+v err=%v", cache.calls, ctx.Err(), page, err)
	}
	engine.cache = NewMemoryCache()
	for range 2 {
		page, err = engine.Discover(t.Context(), 0, "", 12)
		if err != nil || len(page.Items) != 2 || page.Items[0].Reaction.Liked {
			t.Fatal(page, err)
		}
	}
	if repo.listCalls != 2 {
		t.Fatalf("expected one fallback and one refill, got %d", repo.listCalls)
	}
}

func TestRecommendationCacheFailureSkipsRemainingIOForOnePage(t *testing.T) {
	_, engine, _ := discoveryFixture()
	cache := &failingPageCache{}
	engine.cache = cache
	first, err := engine.Recommendations(t.Context(), 9, "", 1)
	if err != nil || !first.HasMore || cache.calls != 1 {
		t.Fatalf("snapshot write failure: calls=%d page=%+v err=%v", cache.calls, first, err)
	}
	next, err := engine.Recommendations(t.Context(), 9, first.NextCursor, 1)
	if err != nil || len(next.Items) != 1 || next.Items[0].Video.ID != 3 || cache.calls != 2 {
		t.Fatalf("local continuation: calls=%d page=%+v err=%v", cache.calls, next, err)
	}
}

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

type blockingProjection struct{ *projectionCacheSpy }

func (blockingProjection) Delete(ctx context.Context, keys ...string) error {
	<-ctx.Done()
	return ctx.Err()
}
func (blockingProjection) ApplyProjection(ctx context.Context, update domain.HeatUpdate) error {
	<-ctx.Done()
	return ctx.Err()
}
func (blockingProjection) ApplyHeat(ctx context.Context, event domain.Event, now time.Time) error {
	<-ctx.Done()
	return ctx.Err()
}

type durableProjection struct{ *testRepo }

func (r durableProjection) ApplyBehaviorProjection(ctx context.Context, event domain.Event) (domain.HeatUpdate, error) {
	return domain.HeatUpdate{}, r.ApplyBehavior(ctx, event)
}

func TestOptionalCacheWritesRespectBudgets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		c := blockingProjection{}
		e := New(nil, c, Config{})
		for _, fn := range []func(context.Context, int64) error{e.Invalidate, e.InvalidateCounts} {
			start := time.Now()
			if err := fn(ctx, 1); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 100*time.Millisecond {
				t.Fatal(err, time.Since(start))
			}
		}
		event := domain.Event{ID: "view", Type: "behavior.recorded", OccurredAt: 1, Data: domain.EventData{Kind: "view", VideoID: 1, Delta: 1}}
		base := &testRepo{}
		for _, repo := range []domain.Repository{base, durableProjection{base}} {
			start := time.Now()
			if err := NewBehaviorProcessor(repo, c).Handle(ctx, event); err != nil || time.Since(start) != 200*time.Millisecond {
				t.Fatal(err, time.Since(start))
			}
		}
		if len(base.applied) != 2 || ctx.Err() != nil {
			t.Fatal(base.applied, ctx.Err())
		}
	})
}

type corruptPublicCache struct {
	Cache
	prefix, value string
	repaired      bool
}

func (c *corruptPublicCache) GetMany(ctx context.Context, keys []string) (map[string][]byte, error) {
	if len(keys) == 1 && strings.HasPrefix(keys[0], c.prefix) && !c.repaired {
		return map[string][]byte{keys[0]: []byte(c.value)}, nil
	}
	return c.Cache.GetMany(ctx, keys)
}
func (c *corruptPublicCache) Set(ctx context.Context, key string, data []byte, ttl time.Duration) error {
	if strings.HasPrefix(key, c.prefix) {
		c.repaired = true
	}
	return c.Cache.Set(ctx, key, data, ttl)
}

func TestPublicCacheRepairsCorruptEntries(t *testing.T) {
	for _, prefix := range []string{"index:", "hot:active:", "recommend:guest:"} {
		for _, bad := range []string{"{", "null", "[0]", "[1,1]", "{}", "[{\"i\":1,\"a\":11,\"t\":3},{\"i\":1,\"a\":11,\"t\":3}]"} {
			repo, e, now := discoveryFixture()
			repo.hot = map[int64][]domain.Score{now.UnixMilli() / 60000: {{VideoID: 1, Score: 2}, {VideoID: 2, Score: 1}}}
			cache := &corruptPublicCache{Cache: e.cache, prefix: prefix, value: bad}
			e.cache = cache
			read := e.Discover
			switch prefix {
			case "hot:active:":
				read = e.Hot
			case "recommend:guest:":
				read = e.Recommendations
			}
			for range 2 {
				page, err := read(t.Context(), 0, "", 1)
				if err != nil || len(page.Items) != 1 || !page.HasMore || !cache.repaired {
					t.Fatalf("%s / %s: page=%+v err=%v", prefix, bad, page, err)
				}
			}
		}
	}
}

func TestHotContinuationUsesOnlyMatchingSnapshot(t *testing.T) {
	repo, e, now := discoveryFixture()
	repo.hot = map[int64][]domain.Score{now.UnixMilli() / 60000: {{VideoID: 1, Score: 2}, {VideoID: 2, Score: 1}}}
	first, err := e.Hot(t.Context(), 0, "", 1)
	if err != nil || !first.HasMore {
		t.Fatal(first, err)
	}
	var cursor rankCursor
	if err = decodeOpaque(first.NextCursor, &cursor); err != nil {
		t.Fatal(err)
	}
	key := "hot:snapshot:" + cursor.Snapshot
	if err = e.cache.Set(t.Context(), key, []byte("{}"), time.Minute); err != nil {
		t.Fatal(err)
	}
	last, err := e.Hot(t.Context(), 0, first.NextCursor, 1)
	if err != nil || len(last.Items) != 1 || last.Items[0].Video.ID != 2 {
		t.Fatal(last, err)
	}
	if err = e.local.Delete(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Hot(t.Context(), 0, first.NextCursor, 1); !errors.Is(err, domain.ErrExpired) {
		t.Fatal(err)
	}
}
