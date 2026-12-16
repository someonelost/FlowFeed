package feed

import (
	"context"
	"errors"
	"flowfeed/internal/domain"
	"testing"
	"time"
)

type projectionRepoSpy struct {
	*testRepo
	version    int64
	snapshots  int
	aggregates int
	minute     int64
}

func (r *projectionRepoSpy) HeatVersion(context.Context) (int64, error) { return r.version, nil }
func (r *projectionRepoSpy) HeatSnapshot(context.Context, int64) (domain.HeatSnapshot, error) {
	r.snapshots++
	return domain.HeatSnapshot{Version: r.version, Minute: r.minute, Buckets: r.hot}, nil
}
func (r *projectionRepoSpy) HotScores(context.Context, int64, int64, int) ([]domain.Score, error) {
	r.aggregates++
	return nil, errors.New("full SQL aggregate must not run on projection path")
}

type projectionCacheSpy struct {
	*MemoryCache
	version  int64
	rows     []domain.Score
	rebuilds int
	missing  bool
}

func (c *projectionCacheSpy) ProjectedScores(_ context.Context, v, m int64, ttl time.Duration) ([]domain.Score, error) {
	if c.missing || c.version < v {
		return nil, errCacheMiss
	}
	return c.rows, nil
}
func (c *projectionCacheSpy) ReplaceProjection(_ context.Context, s domain.HeatSnapshot) error {
	c.version = s.Version
	c.rebuilds++
	c.missing = false
	c.rows = []domain.Score{{VideoID: 1, Score: 3}}
	return nil
}
func (c *projectionCacheSpy) ApplyProjection(context.Context, domain.HeatUpdate) error { return nil }

func TestProjectionHealthyReadAvoidsSQLAggregation(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	minute := now.UnixMilli() / 60000
	r := &projectionRepoSpy{testRepo: &testRepo{}, version: 8, minute: minute}
	c := &projectionCacheSpy{MemoryCache: NewMemoryCache(), version: 8, rows: []domain.Score{{VideoID: 1, Score: 3}}}
	e := New(r, c, Config{Now: func() time.Time { return now }})
	rows, err := e.read().hotScores(context.Background(), minute)
	if err != nil || len(rows) != 1 || r.snapshots != 0 || r.aggregates != 0 {
		t.Fatalf("rows=%v err=%v snapshot=%d aggregate=%d", rows, err, r.snapshots, r.aggregates)
	}
	c.missing = true
	r.hot = map[int64][]domain.Score{minute: {{VideoID: 1, Score: 3}}}
	rows, err = e.read().hotScores(context.Background(), minute)
	if err != nil || len(rows) != 1 || c.rebuilds != 1 || r.snapshots != 1 || r.aggregates != 0 {
		t.Fatalf("recovery rows=%v err=%v rebuild=%d snapshot=%d aggregate=%d", rows, err, c.rebuilds, r.snapshots, r.aggregates)
	}
}

func TestHotSharedActiveDoesNotExtendOriginalExpiry(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	clock := func() time.Time { return now }
	r := &testRepo{videos: map[int64]domain.Video{1: video(1, 2, 100)}, hot: map[int64][]domain.Score{now.UnixMilli() / 60000: {{VideoID: 1, Score: 3}}}}
	cache := NewMemoryCache()
	cache.now = clock
	config := Config{Now: clock, HotResultTTL: 20 * time.Second, HotSnapshotTTL: 30 * time.Second}
	a := New(r, cache, config)
	if _, err := a.Hot(context.Background(), 0, "", 10); err != nil {
		t.Fatal(err)
	}
	now = now.Add(15 * time.Second)
	b := New(r, cache, config)
	if _, err := b.Hot(context.Background(), 0, "", 10); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	if _, err := b.Hot(context.Background(), 0, "", 10); err != nil {
		t.Fatal("fresh request reused expired shared snapshot", err)
	}
}
