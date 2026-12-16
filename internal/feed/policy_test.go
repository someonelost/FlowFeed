package feed

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

func TestCachePolicyDefaultsAndJitterBounds(t *testing.T) {
	c := defaults(Config{})
	if c.HeadIndexTTL != 5*time.Second || c.PageIndexTTL != 30*time.Second || c.CardTTL != 2*time.Minute || c.CountTTL != 5*time.Second || c.HotResultTTL != 15*time.Second || c.HotSnapshotTTL != time.Minute {
		t.Fatalf("wrong defaults: %+v", c)
	}
	for _, fraction := range []float64{-1, 0, .5, 1, 2} {
		got := jitterTTL(time.Second, fraction)
		if got < 900*time.Millisecond || got > time.Second {
			t.Fatalf("jitter outside downward 10%%: fraction=%f ttl=%s", fraction, got)
		}
	}
	if jitterTTL(time.Second, 0) != time.Second || jitterTTL(time.Second, 1) != 900*time.Millisecond {
		t.Fatal("jitter endpoints changed")
	}
	invalid := defaults(Config{HeadIndexTTL: -time.Second, PageIndexTTL: time.Hour, CardTTL: 2 * time.Hour, CountTTL: time.Hour, HotResultTTL: time.Hour, HotSnapshotTTL: time.Hour})
	if invalid.HeadIndexTTL != c.HeadIndexTTL || invalid.PageIndexTTL != c.PageIndexTTL || invalid.CardTTL != c.CardTTL || invalid.CountTTL != c.CountTTL || invalid.HotResultTTL != c.HotResultTTL || invalid.HotSnapshotTTL != c.HotSnapshotTTL {
		t.Fatal("unbounded direct config accepted")
	}
}

func TestLayeredCachesExpireIndependently(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	m := NewMemoryCache()
	m.now = func() time.Time { return now }
	v := video(2, 7, 100)
	r := &testRepo{listed: []domain.Video{v}, videos: map[int64]domain.Video{2: v}}
	e := New(r, m, Config{Now: func() time.Time { return now }, HeadIndexTTL: time.Second, PageIndexTTL: 4 * time.Second, CountTTL: 2 * time.Second, CardTTL: 8 * time.Second})
	e.jitter = func() float64 { return 0 }
	if _, err := e.Discover(ctx, 9, "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.read().candidates(ctx, "discover", domain.VideoQuery{Before: domain.Cursor{Time: 200, ID: 10}, Limit: 3}); err != nil {
		t.Fatal(err)
	}
	if len(m.entries) != 4 {
		t.Fatalf("expected two indexes/card/count; got %d", len(m.entries))
	}
	counts := func() (head, page, author, count int) {
		for key, entry := range m.entries {
			if !now.Before(entry.expires) {
				continue
			}
			switch {
			case strings.HasPrefix(key, "card:v2:"):
				author++
			case strings.HasPrefix(key, "count:"):
				count++
			case strings.HasPrefix(key, "index:"):
				if entry.expires.Sub(time.Unix(1000, 0)) == time.Second {
					head++
				} else {
					page++
				}
			}
		}
		return
	}
	now = now.Add(time.Second)
	if a, b, c, d := counts(); a != 0 || b != 1 || c != 1 || d != 1 {
		t.Fatalf("head expiry: %d %d %d %d", a, b, c, d)
	}
	now = now.Add(time.Second)
	if a, b, c, d := counts(); a != 0 || b != 1 || c != 1 || d != 0 {
		t.Fatalf("count expiry: %d %d %d %d", a, b, c, d)
	}
	now = now.Add(2 * time.Second)
	if a, b, c, d := counts(); a != 0 || b != 0 || c != 1 || d != 0 {
		t.Fatalf("page expiry: %d %d %d %d", a, b, c, d)
	}
	now = now.Add(4 * time.Second)
	if a, b, c, d := counts(); a+b+c+d != 0 {
		t.Fatal("author TTL failed")
	}
}

func TestMetadataPayloadContainsOnlyAuthorAndCountInvalidationPreservesIt(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryCache()
	v := video(3, 7, 100)
	r := &testRepo{videos: map[int64]domain.Video{3: v}, counters: map[int64]domain.Counts{3: {Likes: 10}}}
	e := New(r, m, Config{})
	cards, err := e.read().assemble(ctx, 9, []domain.Video{v})
	if err != nil || len(cards) != 1 || !cards[0].Reaction.Liked || cards[0].Video.ID != v.ID {
		t.Fatalf("bad assembled card: %+v %v", cards, err)
	}
	got, _ := m.GetMany(ctx, []string{cardKey(3), countKey(3)})
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(got[cardKey(3)], &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 1 || payload["author"] == nil {
		t.Fatalf("redundant or private metadata: %s", got[cardKey(3)])
	}
	if !strings.HasPrefix(cardKey(3), "card:v2:") {
		t.Fatal("legacy payload not isolated")
	}
	if err := e.InvalidateCounts(ctx, 3); err != nil {
		t.Fatal(err)
	}
	got, _ = m.GetMany(ctx, []string{cardKey(3), countKey(3)})
	if got[cardKey(3)] == nil || got[countKey(3)] != nil {
		t.Fatal("count invalidation removed author or retained count")
	}
	if err := e.Invalidate(ctx, 3); err != nil {
		t.Fatal(err)
	}
	got, _ = m.GetMany(ctx, []string{cardKey(3)})
	if len(got) != 0 {
		t.Fatal("full invalidation retained metadata")
	}
}

type profileCacheRepo struct {
	*testRepo
	name string
}

func (r *profileCacheRepo) Users(_ context.Context, ids []int64) (map[int64]domain.User, error) {
	users := make(map[int64]domain.User, len(ids))
	for _, id := range ids {
		users[id] = domain.User{ID: id, Username: "author", DisplayName: r.name, PasswordHash: "must-not-leak"}
	}
	return users, nil
}

func TestMetadataProfileStalenessBoundedByCardTTL(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	m := NewMemoryCache()
	m.now = func() time.Time { return now }
	v := video(3, 7, 100)
	r := &profileCacheRepo{testRepo: &testRepo{videos: map[int64]domain.Video{3: v}}, name: "before"}
	e := New(r, m, Config{Now: func() time.Time { return now }, CardTTL: time.Second})
	e.jitter = func() float64 { return 0 }
	read := func(want string) {
		t.Helper()
		cards, err := e.read().assemble(ctx, 9, []domain.Video{v})
		if err != nil || len(cards) != 1 || cards[0].Author.DisplayName != want || cards[0].Author.PasswordHash != "" {
			t.Fatalf("profile: %+v %v", cards, err)
		}
	}
	read("before")
	r.name = "after"
	read("before")
	now = now.Add(time.Second)
	read("after")
}
