package feed

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"strata/internal/domain"
)

func TestObservedSourceCountsOnlyLeaderLoadNotFlightFollowers(t *testing.T) {
	const readers = 24
	lookups := make(chan struct{}, readers+2)
	cache := ObserveCache(NewMemoryCache(), func(_, operation, _ string, count int) {
		if operation == "get" {
			for i := 0; i < count; i++ {
				lookups <- struct{}{}
			}
		}
	})
	var observations, loads atomic.Int64
	engine := New(nil, cache, Config{OnSourceRead: func(category string, _ time.Duration, err error) {
		if category != "index" || err != nil {
			t.Errorf("unexpected source observation %s %v", category, err)
		}
		observations.Add(1)
	}})
	release := make(chan struct{})
	var work sync.WaitGroup
	for i := 0; i < readers; i++ {
		work.Add(1)
		go func() {
			defer work.Done()
			data, err := engine.read().loadTTL(context.Background(), "index:fixture", nil, time.Minute, func() ([]byte, error) { loads.Add(1); <-release; return []byte(`[]`), nil })
			if err != nil || string(data) != `[]` {
				t.Errorf("%s %v", data, err)
			}
		}()
	}
	// Every reader performs one initial lookup, and the blocked leader performs
	// one recheck. Delayed followers can safely see the fill after release.
	for i := 0; i < readers+1; i++ {
		select {
		case <-lookups:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("readers did not reach the cache")
		}
	}
	close(release)
	work.Wait()
	if loads.Load() != 1 || observations.Load() != 1 {
		t.Fatalf("loads=%d observations=%d", loads.Load(), observations.Load())
	}
}

type observedProjectionFixture struct {
	*MemoryCache
	calls []string
}

func (c *observedProjectionFixture) ProjectedScores(context.Context, int64, int64, time.Duration) ([]domain.Score, error) {
	c.calls = append(c.calls, "read")
	return nil, errCacheMiss
}
func (c *observedProjectionFixture) ReplaceProjection(context.Context, domain.HeatSnapshot) error {
	c.calls = append(c.calls, "replace")
	return nil
}
func (c *observedProjectionFixture) ApplyProjection(context.Context, domain.HeatUpdate) error {
	c.calls = append(c.calls, "apply")
	return nil
}

type observedFailureCache struct{ *MemoryCache }

func (c observedFailureCache) GetMany(context.Context, []string) (map[string][]byte, error) {
	return nil, context.DeadlineExceeded
}

func TestObservedCachePreservesProjectionCapabilityAndErrors(t *testing.T) {
	var labels [][3]string
	observe := func(category, operation, outcome string, _ int) {
		labels = append(labels, [3]string{category, operation, outcome})
	}
	if _, ok := ObserveCache(NewMemoryCache(), observe).(projectionCache); ok {
		t.Fatal("wrapper invented projection support")
	}
	base := &observedProjectionFixture{MemoryCache: NewMemoryCache()}
	wrapped, ok := ObserveCache(base, observe).(projectionCache)
	if !ok {
		t.Fatal("wrapper removed Redis projection contract")
	}
	if _, err := wrapped.ProjectedScores(context.Background(), 4, 100, time.Second); !errors.Is(err, errCacheMiss) {
		t.Fatal(err)
	}
	if err := wrapped.ReplaceProjection(context.Background(), domain.HeatSnapshot{}); err != nil {
		t.Fatal(err)
	}
	if err := wrapped.ApplyProjection(context.Background(), domain.HeatUpdate{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(base.calls, []string{"read", "replace", "apply"}) {
		t.Fatal(base.calls)
	}
	if !reflect.DeepEqual(labels, [][3]string{{"projection", "projection", "miss"}, {"projection", "projection", "ok"}, {"projection", "projection", "ok"}}) {
		t.Fatal(labels)
	}
}

func TestObservedCacheCountsKeysWithoutExposingIdentity(t *testing.T) {
	ctx := context.Background()
	base := NewMemoryCache()
	_ = base.Set(ctx, "card:v2:777", []byte(`public`), time.Minute)
	observed := map[[3]string]int{}
	wrapped := ObserveCache(base, func(category, operation, outcome string, count int) {
		observed[[3]string{category, operation, outcome}] += count
	})
	values, err := wrapped.GetMany(ctx, []string{"card:v2:777", "count:777", "index:opaque-secret-viewer", "recommend:snapshot:private-token"})
	if err != nil || string(values["card:v2:777"]) != "public" {
		t.Fatalf("wrapper changed result: %v %v", values, err)
	}
	for label, want := range map[[3]string]int{{"author", "get", "hit"}: 1, {"count", "get", "miss"}: 1, {"index", "get", "miss"}: 1, {"recommendation", "get", "miss"}: 1} {
		if observed[label] != want {
			t.Fatalf("%v: %v", label, observed)
		}
	}
	failed := ObserveCache(observedFailureCache{NewMemoryCache()}, func(category, operation, outcome string, count int) {
		observed[[3]string{category, operation, outcome}] += count
	})
	if _, err = failed.GetMany(ctx, []string{"count:888"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if observed[[3]string{"count", "get", "error"}] != 1 || observed[[3]string{"count", "get", "miss"}] != 1 {
		t.Fatal("transport failure was counted as a cache miss", observed)
	}
}

func TestDiscoverSourceBudgetAndViewerIsolation(t *testing.T) {
	repo := &testRepo{videos: map[int64]domain.Video{}}
	for i := int64(1); i <= 13; i++ {
		v := video(i, i+1, 100-i)
		repo.listed = append(repo.listed, v)
		repo.videos[v.ID] = v
	}
	reads := map[string]int{}
	gets := 0
	cache := ObserveCache(NewMemoryCache(), func(_, op, _ string, n int) {
		if op == "get" {
			gets += n
		}
	})
	engine := New(repo, cache, Config{OnSourceRead: func(category string, _ time.Duration, _ error) { reads[category]++ }})
	for _, viewer := range []int64{9, 8, 0} {
		clear(reads)
		gets = 0
		page, err := engine.Discover(t.Context(), viewer, "", 12)
		if err != nil || len(page.Items) != 12 || page.Items[0].Reaction.Liked != (viewer == 9) {
			t.Fatalf("viewer %d: %v", viewer, err)
		}
		expected := map[string]int{"content": 1}
		if viewer != 0 {
			expected["reactions"] = 1
		}
		wantKeys := 27
		if viewer == 9 {
			expected["index"], expected["author"], expected["count"] = 1, 1, 1
			wantKeys++
		}
		if !reflect.DeepEqual(reads, expected) || gets != wantKeys {
			t.Fatalf("viewer %d: reads %v keys %d", viewer, reads, gets)
		}
	}
}
