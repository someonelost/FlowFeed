package feed

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

// Models a cache lookup begun before another request completed its fill. The
// stale miss reaches the flight group after that earlier flight has left it.
type delayedMissCache struct {
	Cache
	value []byte
	reads int
}

func (c *delayedMissCache) GetMany(_ context.Context, keys []string) (map[string][]byte, error) {
	c.reads++
	if c.reads == 1 {
		return map[string][]byte{}, nil
	}
	return map[string][]byte{keys[0]: c.value}, nil
}
func (c *delayedMissCache) Set(context.Context, string, []byte, time.Duration) error { return nil }

func TestLoadRechecksCacheAfterBecomingFlightLeader(t *testing.T) {
	c := &delayedMissCache{value: []byte(`[]`)}
	e := New(nil, c, Config{})
	called := false
	got, err := e.read().loadTTL(context.Background(), "index:example", nil, e.cfg.CacheTTL, func() ([]byte, error) {
		called = true
		return []byte(`[{"i":1}]`), nil
	})
	if err != nil || called || string(got) != `[]` {
		t.Fatalf("stale miss repeated database load: called=%v value=%s err=%v", called, got, err)
	}
}

func TestMemoryAggregateUsesAppliedMinuteBuckets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Truncate(time.Minute)
	m := NewMemoryCache()
	minute := now.UnixMilli() / 60000
	for _, e := range []domain.Event{
		{ID: "a", OccurredAt: now.UnixMilli(), Data: domain.EventData{VideoID: 2, Kind: "view", Delta: 1}},
		{ID: "b", OccurredAt: now.Add(-59 * time.Minute).UnixMilli(), Data: domain.EventData{VideoID: 10, Kind: "view", Delta: 1}},
	} {
		if err := m.ApplyHeat(ctx, e, now); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := m.Aggregate(ctx, fmt.Sprintf("hot:window:%d", minute), nil, time.Second)
	if err != nil || len(rows) != 2 || rows[0].VideoID != 10 || rows[1].VideoID != 2 {
		t.Fatalf("memory aggregate does not reflect heat: rows=%+v err=%v", rows, err)
	}
	rows, err = m.Aggregate(ctx, fmt.Sprintf("hot:window:%d", minute+1), nil, time.Second)
	if err != nil || len(rows) != 1 || rows[0].VideoID != 2 {
		t.Fatalf("60-minute boundary incorrect: rows=%+v err=%v", rows, err)
	}
}

func TestHotSnapshotPaginationSkipsDeletedEntriesWithoutDuplicates(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	minute := now.UnixMilli() / 60000
	a, b, c := video(5, 2, 100), video(3, 2, 100), video(1, 2, 100)
	r := &testRepo{videos: map[int64]domain.Video{5: a, 3: b, 1: c}, hot: map[int64][]domain.Score{minute: {
		{VideoID: 5, Score: 10}, {VideoID: 4, Score: 9}, {VideoID: 3, Score: 8}, {VideoID: 2, Score: 7}, {VideoID: 1, Score: 6},
	}}}
	e := New(r, NewMemoryCache(), Config{Now: func() time.Time { return now }})
	seen := map[int64]bool{}
	cursor := ""
	for i := 0; i < 5; i++ {
		page, err := e.Hot(context.Background(), 0, cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, card := range page.Items {
			if seen[card.Video.ID] {
				t.Fatalf("duplicate %d", card.Video.ID)
			}
			seen[card.Video.ID] = true
		}
		if !page.HasMore {
			break
		}
		if page.NextCursor == cursor {
			t.Fatal("cursor did not advance")
		}
		cursor = page.NextCursor
	}
	if len(seen) != 3 || !seen[5] || !seen[3] || !seen[1] {
		t.Fatalf("missing visible entries: %v", seen)
	}
}

type failingPromotionRepo struct{ *routingTestRepo }

func (*failingPromotionRepo) MarkPullAuthor(context.Context, int64) error {
	return errors.New("database unavailable")
}

func TestLargeAuthorDoesNotAcknowledgeFailedPromotion(t *testing.T) {
	v := video(1, 2, 100)
	r := &failingPromotionRepo{&routingTestRepo{testRepo: &testRepo{videos: map[int64]domain.Video{1: v}, followerCount: 10}}}
	p := NewProcessor(r, nil, Config{FanoutThreshold: 10})
	err := p.Handle(context.Background(), domain.Event{ID: "large", Type: "video.published", Data: domain.EventData{VideoID: 1, AuthorID: 2}})
	if err == nil || len(r.inboxWrites) != 0 {
		t.Fatalf("lost promotion event: err=%v writes=%v", err, r.inboxWrites)
	}
}

type hydrationRepo struct {
	*testRepo
	countsCalls atomic.Int64
	started     chan struct{}
	release     chan struct{}
	once        sync.Once
}

type unavailableCache struct{ Cache }

func (unavailableCache) GetMany(context.Context, []string) (map[string][]byte, error) {
	return nil, errors.New("redis unavailable")
}
func (unavailableCache) Set(context.Context, string, []byte, time.Duration) error {
	return errors.New("redis unavailable")
}
func (unavailableCache) Aggregate(context.Context, string, map[int64][]domain.Score, time.Duration) ([]domain.Score, error) {
	return nil, errors.New("redis unavailable")
}

type hotCountRepo struct {
	*testRepo
	calls int
}

func (r *hotCountRepo) HotScores(ctx context.Context, from, to int64, n int) ([]domain.Score, error) {
	r.calls++
	return r.testRepo.HotScores(ctx, from, to, n)
}
func TestRedisOutageStillReusesLocalHotCheckpoint(t *testing.T) {
	now := time.Now()
	v := video(1, 2, 100)
	r := &hotCountRepo{testRepo: &testRepo{videos: map[int64]domain.Video{1: v}, hot: map[int64][]domain.Score{now.UnixMilli() / 60000: {{VideoID: 1, Score: 1}}}}}
	e := New(r, unavailableCache{}, Config{Now: func() time.Time { return now }})
	for i := 0; i < 2; i++ {
		page, err := e.Hot(context.Background(), 0, "", 10)
		if err != nil || len(page.Items) != 1 {
			t.Fatal(page, err)
		}
	}
	if r.calls != 1 {
		t.Fatalf("redis outage repeated SQL aggregate %d times", r.calls)
	}
	now = now.Add(16 * time.Second)
	if _, err := e.Hot(context.Background(), 0, "", 10); err != nil {
		t.Fatal(err)
	}
	if r.calls != 2 {
		t.Fatalf("local checkpoint never refreshed: %d", r.calls)
	}
}

func (r *hydrationRepo) Counts(ctx context.Context, ids []int64) (map[int64]domain.Counts, error) {
	r.countsCalls.Add(1)
	r.once.Do(func() { close(r.started) })
	select {
	case <-r.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return map[int64]domain.Counts{ids[0]: {Likes: 3}}, nil
}
func TestHotCardMissesCoalescedAcrossViewers(t *testing.T) {
	v := video(1, 2, 100)
	r := &hydrationRepo{testRepo: &testRepo{videos: map[int64]domain.Video{1: v}}, started: make(chan struct{}), release: make(chan struct{})}
	e := New(r, NewMemoryCache(), Config{})
	var wg sync.WaitGroup
	var failures atomic.Int64
	wg.Add(2)
	go func() {
		defer wg.Done()
		cards, err := e.read().assemble(context.Background(), 9, []domain.Video{v})
		if err != nil || len(cards) != 1 || !cards[0].Reaction.Liked || cards[0].Counts.Likes != 3 {
			failures.Add(1)
		}
	}()
	<-r.started
	go func() {
		defer wg.Done()
		cards, err := e.read().assemble(context.Background(), 8, []domain.Video{v})
		if err != nil || len(cards) != 1 || cards[0].Reaction.Liked || cards[0].Counts.Likes != 3 {
			failures.Add(1)
		}
	}()
	close(r.release)
	wg.Wait()
	if failures.Load() != 0 || r.countsCalls.Load() != 1 {
		t.Fatalf("hydration failed=%d count source calls=%d", failures.Load(), r.countsCalls.Load())
	}
}
