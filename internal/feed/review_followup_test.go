package feed

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"flowfeed/internal/domain"
)

type reportedWait struct {
	context.Context
	reached chan struct{}
	once    sync.Once
}

func (c *reportedWait) Done() <-chan struct{} {
	c.once.Do(func() { close(c.reached) })
	return c.Context.Done()
}

func TestFlightWaiterRecoversWhenLeaderIsCancelled(t *testing.T) {
	var flights flights
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := make(chan struct{})
	leader := make(chan error, 1)
	go func() {
		_, err := flights.Do(ctx, "same", func() ([]byte, error) { close(start); <-ctx.Done(); return nil, ctx.Err() })
		leader <- err
	}()
	<-start
	waiter := &reportedWait{Context: t.Context(), reached: make(chan struct{})}
	result := make(chan error, 1)
	var retried atomic.Int32
	go func() {
		b, err := flights.Do(waiter, "same", func() ([]byte, error) { retried.Add(1); return []byte("ok"), nil })
		if err == nil && string(b) != "ok" {
			err = errors.New("wrong payload")
		}
		result <- err
	}()
	<-waiter.reached
	cancel()
	if err := <-leader; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := <-result; err != nil || retried.Load() != 1 {
		t.Fatalf("waiter=%v calls=%d", err, retried.Load())
	}
}

type favoritesBarrier struct {
	*testRepo
	favorite         atomic.Bool
	once             sync.Once
	reached, release chan struct{}
}

func (r *favoritesBarrier) Reactions(_ context.Context, _ int64, ids []int64) (map[int64]domain.Reaction, error) {
	block := false
	r.once.Do(func() { block = true; close(r.reached) })
	if block {
		<-r.release
	}
	out := map[int64]domain.Reaction{}
	for _, id := range ids {
		out[id] = domain.Reaction{Favorited: id != 3 || r.favorite.Load()}
	}
	return out, nil
}
func TestFavoritesRechecksMembershipAndFillsPage(t *testing.T) {
	base := &testRepo{videos: map[int64]domain.Video{}}
	for _, i := range []int64{3, 2, 1} {
		v := domain.Video{ID: i, Status: "published", PublishedAt: i, AuthorID: 7}
		base.listed = append(base.listed, v)
		base.videos[i] = v
	}
	repo := &favoritesBarrier{testRepo: base, reached: make(chan struct{}), release: make(chan struct{})}
	repo.favorite.Store(true)
	engine := New(repo, nil, Config{})
	page := make(chan domain.Page, 1)
	errs := make(chan error, 1)
	go func() { p, err := engine.Favorites(t.Context(), 9, "", 1); page <- p; errs <- err }()
	<-repo.reached
	repo.favorite.Store(false)
	close(repo.release)
	p := <-page
	if err := <-errs; err != nil || len(p.Items) != 1 || p.Items[0].Video.ID != 2 || !p.HasMore {
		t.Fatalf("stale member or lost pagination: %+v %v", p, err)
	}
	next, err := engine.Favorites(t.Context(), 9, p.NextCursor, 1)
	var ids []int64
	for _, card := range next.Items {
		ids = append(ids, card.Video.ID)
	}
	if err != nil || !slices.Equal(ids, []int64{1}) || next.HasMore {
		t.Fatalf("continuation %+v %v", next, err)
	}
}

func TestFollowingLateFanoutAppearsOnRefreshNotOlderPage(t *testing.T) {
	newer := domain.Video{ID: 3, AuthorID: 7, Status: "published", PublishedAt: 103}
	first := domain.Video{ID: 2, AuthorID: 7, Status: "published", PublishedAt: 102}
	old := domain.Video{ID: 1, AuthorID: 7, Status: "published", PublishedAt: 101}
	repo := &testRepo{following: []int64{7}, inbox: []domain.Video{first, old},
		videos: map[int64]domain.Video{1: old, 2: first, 3: newer}}
	e := New(repo, nil, Config{})
	p, err := e.Following(t.Context(), 9, "", 1)
	if err != nil || len(p.Items) != 1 || p.Items[0].Video.ID != 2 || !p.HasMore {
		t.Fatal(p, err)
	}
	repo.inbox = append([]domain.Video{newer}, repo.inbox...)
	next, err := e.Following(t.Context(), 9, p.NextCursor, 1)
	if err != nil || len(next.Items) != 1 || next.Items[0].Video.ID != 1 {
		t.Fatal(next, err)
	}
	head, err := e.Following(t.Context(), 9, "", 1)
	if err != nil || len(head.Items) != 1 || head.Items[0].Video.ID != 3 {
		t.Fatal(head, err)
	}
}
