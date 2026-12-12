package feed

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

type testRepo struct {
	domain.Repository
	mu            sync.Mutex
	following     []int64
	videos        map[int64]domain.Video
	listed        []domain.Video
	inbox         []domain.Video
	counters      map[int64]domain.Counts
	listCalls     int
	queries       []domain.VideoQuery
	hot           map[int64][]domain.Score
	applied       []domain.Event
	enqueued      []domain.Event
	followers     []int64
	followerCount int64
	inboxWrites   []domain.InboxItem
}

func (r *testRepo) ListVideos(ctx context.Context, q domain.VideoQuery) ([]domain.Video, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listCalls++
	r.queries = append(r.queries, q)
	out := []domain.Video{}
	for _, v := range r.listed {
		if !before(v, q.Before) {
			continue
		}
		if q.AuthorID > 0 && v.AuthorID != q.AuthorID {
			continue
		}
		if len(q.AuthorIDs) > 0 && !contains(q.AuthorIDs, v.AuthorID) {
			continue
		}
		out = append(out, v)
		if len(out) == q.Limit {
			break
		}
	}
	return out, nil
}
func (r *testRepo) Videos(_ context.Context, ids []int64) ([]domain.Video, error) {
	out := []domain.Video{}
	for _, id := range ids {
		if v, ok := r.videos[id]; ok && v.Status == "published" {
			out = append(out, v)
		}
	}
	return out, nil
}
func (r *testRepo) Video(_ context.Context, id int64) (domain.Video, error) {
	v, ok := r.videos[id]
	if !ok {
		return v, domain.ErrNotFound
	}
	return v, nil
}
func (r *testRepo) FollowingIDs(context.Context, int64) ([]int64, error) { return r.following, nil }
func (r *testRepo) Inbox(context.Context, int64, domain.Cursor, int) ([]domain.Video, error) {
	return r.inbox, nil
}
func (r *testRepo) Users(_ context.Context, ids []int64) (map[int64]domain.User, error) {
	out := map[int64]domain.User{}
	for _, id := range ids {
		out[id] = domain.User{ID: id, Username: "author"}
	}
	return out, nil
}
func (r *testRepo) Counts(context.Context, []int64) (map[int64]domain.Counts, error) {
	if r.counters == nil {
		return map[int64]domain.Counts{}, nil
	}
	return r.counters, nil
}
func (r *testRepo) Reactions(_ context.Context, viewer int64, ids []int64) (map[int64]domain.Reaction, error) {
	out := map[int64]domain.Reaction{}
	for _, id := range ids {
		out[id] = domain.Reaction{Liked: viewer == 9, Following: viewer == 9}
	}
	return out, nil
}
func (r *testRepo) FollowerCount(context.Context, int64) (int64, error) { return r.followerCount, nil }
func (r *testRepo) Followers(_ context.Context, _ int64, after int64, n int) ([]int64, error) {
	out := []int64{}
	for _, id := range r.followers {
		if id > after {
			out = append(out, id)
			if len(out) == n {
				break
			}
		}
	}
	return out, nil
}
func (r *testRepo) AppendInbox(_ context.Context, items []domain.InboxItem) error {
	r.inboxWrites = append(r.inboxWrites, items...)
	return nil
}
func (r *testRepo) Enqueue(_ context.Context, e []domain.Event) error {
	r.enqueued = append(r.enqueued, e...)
	return nil
}
func (r *testRepo) ApplyCounter(_ context.Context, e domain.Event) error {
	r.applied = append(r.applied, e)
	return nil
}
func (r *testRepo) ApplyNotification(context.Context, domain.Event) error { return nil }
func (r *testRepo) ApplyBehavior(_ context.Context, e domain.Event) error {
	r.applied = append(r.applied, e)
	return nil
}
func (r *testRepo) HotScores(_ context.Context, from, to int64, n int) ([]domain.Score, error) {
	out := []domain.Score{}
	for minute, rows := range r.hot {
		if minute*60000 >= from && minute*60000 < to {
			out = append(out, rows...)
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out, nil
}
func contains(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
func video(id, author, at int64) domain.Video {
	return domain.Video{ID: id, AuthorID: author, PublishedAt: at, Status: "published"}
}
func engineFor(r *testRepo) *Engine { return New(r, NewMemoryCache(), Config{}) }

func TestFollowingEmptyNeverQueriesGlobalFeed(t *testing.T) {
	r := &testRepo{}
	page, err := engineFor(r).Following(context.Background(), 1, "", 10)
	if err != nil || len(page.Items) != 0 || r.listCalls != 0 {
		t.Fatalf("unexpected global query: %+v %v calls=%d", page, err, r.listCalls)
	}
}
func TestFollowingMergesDedupeAndRemovesUnfollowed(t *testing.T) {
	a, b, c := video(5, 2, 100), video(4, 2, 100), video(9, 3, 200)
	r := &testRepo{following: []int64{2}, listed: []domain.Video{a, b}, inbox: []domain.Video{c, a}, videos: map[int64]domain.Video{a.ID: a, b.ID: b, c.ID: c}}
	page, err := engineFor(r).Following(context.Background(), 1, "", 2)
	if err != nil || len(page.Items) != 2 || page.Items[0].Video.ID != 5 || page.Items[1].Video.ID != 4 {
		t.Fatalf("bad merge: %+v %v", page, err)
	}
}
func TestFollowingCanonicalizesAuthorsAndKeepsCursor(t *testing.T) {
	a, b, c := video(5, 3, 100), video(4, 2, 100), video(3, 3, 99)
	self, stranger := video(7, 1, 200), video(6, 4, 150)
	repo := &testRepo{
		following: []int64{3, 1, 2, 3},
		listed:    []domain.Video{a, b, c},
		inbox:     []domain.Video{self, stranger, a},
		videos:    map[int64]domain.Video{5: a, 4: b, 3: c, 7: self, 6: stranger},
	}
	engine := engineFor(repo)
	first, err := engine.Following(t.Context(), 1, "", 2)
	if err != nil || len(first.Items) != 2 || first.Items[0].Video.ID != 5 || first.Items[1].Video.ID != 4 ||
		!first.HasMore || first.NextCursor != EncodeCursor(domain.Cursor{Time: 100, ID: 4}, "following:1") {
		t.Fatalf("first page = %+v, err = %v", first, err)
	}
	if got := repo.queries[0].AuthorIDs; !slices.Equal(got, []int64{2, 3}) {
		t.Fatalf("author query = %v", got)
	}
	if !slices.Equal(repo.following, []int64{3, 1, 2, 3}) {
		t.Fatalf("changed repository slice: %v", repo.following)
	}
	last, err := engine.Following(t.Context(), 1, first.NextCursor, 2)
	if err != nil || len(last.Items) != 1 || last.Items[0].Video.ID != 3 || last.HasMore || last.NextCursor != "" {
		t.Fatalf("last page = %+v, err = %v", last, err)
	}
}

type inboxBenchmarkRepo struct{ *testRepo }

func (inboxBenchmarkRepo) PullAuthorIDs(context.Context, []int64, int64) ([]int64, error) {
	return nil, nil
}

func (inboxBenchmarkRepo) MarkPullAuthor(context.Context, int64) error {
	return nil
}

func BenchmarkFollowingMembership(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			const pageSize = 100
			repo := &testRepo{following: make([]int64, count), videos: make(map[int64]domain.Video)}
			for i := range count {
				repo.following[i] = int64(i + 2)
			}
			for i := range pageSize + 1 {
				v := video(int64(i+1), int64(count-i+1), int64(pageSize+1-i))
				repo.inbox = append(repo.inbox, v)
				repo.videos[v.ID] = v
			}
			engine := New(inboxBenchmarkRepo{repo}, nil, Config{})
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				p, err := engine.Following(ctx, 1, "", pageSize)
				if err != nil || len(p.Items) != pageSize || !p.HasMore {
					b.Fatalf("expected a full page with a continuation, got %d items, hasMore=%t, err=%v", len(p.Items), p.HasMore, err)
				}
			}
		})
	}
}

func TestDiscoverFiltersCachedDeletedVideoAndKeepsViewerStatePrivate(t *testing.T) {
	a, b := video(2, 2, 100), video(1, 2, 100)
	r := &testRepo{listed: []domain.Video{a, b}, videos: map[int64]domain.Video{2: a, 1: b}}
	e := engineFor(r)
	first, err := e.Discover(context.Background(), 9, "", 1)
	if err != nil || len(first.Items) != 1 || !first.Items[0].Reaction.Liked {
		t.Fatal(first, err)
	}
	delete(r.videos, 2)
	next, err := e.Discover(context.Background(), 8, "", 2)
	if err != nil || len(next.Items) != 1 || next.Items[0].Video.ID != 1 || next.Items[0].Reaction.Liked {
		t.Fatalf("stale/private card: %+v %v", next, err)
	}
}
func TestDiscoverSameTimestampPagination(t *testing.T) {
	rows := []domain.Video{video(3, 2, 100), video(2, 2, 100), video(1, 2, 100)}
	r := &testRepo{listed: rows, videos: map[int64]domain.Video{3: rows[0], 2: rows[1], 1: rows[2]}}
	e := engineFor(r)
	a, err := e.Discover(context.Background(), 0, "", 2)
	if err != nil || !a.HasMore || len(a.Items) != 2 {
		t.Fatal(a, err)
	}
	b, err := e.Discover(context.Background(), 0, a.NextCursor, 2)
	if err != nil || len(b.Items) != 1 || b.Items[0].Video.ID != 1 || b.HasMore {
		t.Fatal(b, err)
	}
}
func TestHotSnapshotStableAndExpiry(t *testing.T) {
	now := time.Unix(1733011200, 0)
	m := NewMemoryCache()
	m.now = func() time.Time { return now }
	a, b := video(2, 2, 100), video(1, 2, 100)
	r := &testRepo{videos: map[int64]domain.Video{2: a, 1: b}, hot: map[int64][]domain.Score{now.UnixMilli() / 60000: {{VideoID: 2, Score: 5}, {VideoID: 1, Score: 5}}}}
	e := New(r, m, Config{Now: func() time.Time { return now }})
	first, err := e.Hot(context.Background(), 0, "", 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].Video.ID != 2 || !first.HasMore {
		t.Fatal(first, err)
	}
	r.hot = map[int64][]domain.Score{}
	second, err := e.Hot(context.Background(), 0, first.NextCursor, 1)
	if err != nil || len(second.Items) != 1 || second.Items[0].Video.ID != 1 {
		t.Fatal(second, err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := e.Hot(context.Background(), 0, first.NextCursor, 1); !errors.Is(err, domain.ErrExpired) {
		t.Fatalf("expired accepted: %v", err)
	}
}

func TestMemoryHeatDuplicateAndWindow(t *testing.T) {
	now := time.Unix(1733011200, 0)
	m := NewMemoryCache()
	e := domain.Event{ID: "a", OccurredAt: now.UnixMilli(), Data: domain.EventData{VideoID: 1, Kind: "view", Delta: 1}}
	if err := m.ApplyHeat(context.Background(), e, now); err != nil {
		t.Fatal(err)
	}
	_ = m.ApplyHeat(context.Background(), e, now)
	if m.heat[now.UnixMilli()/60000][1] != 1 {
		t.Fatal("duplicate heat")
	}
	e.ID = "expired"
	e.OccurredAt = now.Add(-time.Hour).UnixMilli()
	_ = m.ApplyHeat(context.Background(), e, now)
	if len(m.heat) != 1 {
		t.Fatal("expired bucket counted")
	}
}

type routingTestRepo struct {
	*testRepo
	pull     []int64
	promoted []int64
}

func (r *routingTestRepo) PullAuthorIDs(context.Context, []int64, int64) ([]int64, error) {
	return r.pull, nil
}
func (r *routingTestRepo) MarkPullAuthor(_ context.Context, id int64) error {
	r.promoted = append(r.promoted, id)
	return nil
}

func TestHybridRoutingPullsOnlySelectedAuthorsAndMergesInbox(t *testing.T) {
	a, b := video(5, 2, 100), video(6, 3, 200)
	base := &testRepo{following: []int64{2, 3}, listed: []domain.Video{b, a}, inbox: []domain.Video{a}, videos: map[int64]domain.Video{5: a, 6: b}}
	r := &routingTestRepo{testRepo: base, pull: []int64{3}}
	e := New(r, NewMemoryCache(), Config{})
	page, err := e.Following(context.Background(), 1, "", 10)
	if err != nil || len(page.Items) != 2 || page.Items[0].Video.ID != 6 || len(base.queries) != 1 || len(base.queries[0].AuthorIDs) != 1 || base.queries[0].AuthorIDs[0] != 3 {
		t.Fatalf("hybrid %+v queries=%+v err=%v", page, base.queries, err)
	}
}

func TestLargeAuthorPromotionPersistedBeforeSkippingFanout(t *testing.T) {
	v := video(1, 2, 100)
	r := &routingTestRepo{testRepo: &testRepo{videos: map[int64]domain.Video{1: v}, followerCount: 10}}
	p := NewProcessor(r, New(r, nil, Config{}), Config{FanoutThreshold: 10})
	if err := p.Handle(context.Background(), domain.Event{ID: "large", Type: "video.published", Data: domain.EventData{VideoID: 1, AuthorID: 2}}); err != nil || len(r.promoted) != 1 || r.promoted[0] != 2 {
		t.Fatalf("not sticky %+v %v", r.promoted, err)
	}
}
