package feed

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"strata/internal/domain"
)

type discoveryTestRepo struct {
	*testRepo
	candidates []domain.RecommendationCandidate
}

func (r *discoveryTestRepo) RecommendationCandidates(context.Context, int64, int64, int) ([]domain.RecommendationCandidate, error) {
	return append([]domain.RecommendationCandidate(nil), r.candidates...), nil
}
func (r *discoveryTestRepo) SearchVideos(ctx context.Context, q string, c domain.Cursor, n int) ([]domain.Video, domain.Cursor, error) {
	all, err := r.ListVideos(ctx, domain.VideoQuery{Before: c, Limit: 1000})
	if err != nil {
		return nil, domain.Cursor{}, err
	}
	out := []domain.Video{}
	for _, v := range all {
		if strings.Contains(v.Title, q) {
			out = append(out, v)
			if len(out) == n {
				break
			}
		}
	}
	return out, domain.Cursor{}, nil
}
func discoveryFixture() (*discoveryTestRepo, *Engine, *time.Time) {
	now := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)
	r := &discoveryTestRepo{testRepo: &testRepo{videos: map[int64]domain.Video{}}}
	for _, v := range []domain.Video{{ID: 1, AuthorID: 11, Title: "原创电影", PublishedAt: 3, Status: "published"}, {ID: 2, AuthorID: 11, Title: "原创电影", PublishedAt: 2, Status: "published"}, {ID: 3, AuthorID: 12, Title: "原创电影", PublishedAt: 1, Status: "published"}} {
		r.videos[v.ID] = v
		r.listed = append(r.listed, v)
		r.candidates = append(r.candidates, domain.RecommendationCandidate{Video: v, Score: float64(10 - v.ID)})
	}
	e := New(r, NewMemoryCache(), Config{Now: func() time.Time { return now }})
	return r, e, &now
}
func TestRecommendationSnapshotDiversifiesAndKeepsViewerPrivate(t *testing.T) {
	r, e, _ := discoveryFixture()
	ctx := context.Background()
	first, err := e.Recommendations(ctx, 9, "", 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].Video.ID != 1 || !first.Items[0].Reaction.Liked || !first.HasMore {
		t.Fatalf("first %+v %v", first, err)
	}
	if _, err = e.Recommendations(ctx, 8, first.NextCursor, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("cross-user cursor: %v", err)
	}
	// A changed candidate ranking cannot change the existing session snapshot.
	r.candidates = nil
	second, err := e.Recommendations(ctx, 9, first.NextCursor, 1)
	if err != nil || len(second.Items) != 1 || second.Items[0].Video.ID != 3 {
		t.Fatalf("author diversification %+v %v", second, err)
	}
	delete(r.videos, 2)
	last, err := e.Recommendations(ctx, 9, second.NextCursor, 1)
	if err != nil || len(last.Items) != 0 || last.HasMore {
		t.Fatalf("deleted entry visible %+v %v", last, err)
	}
}
func TestRecommendationSnapshotExpiryAndMalformedCursor(t *testing.T) {
	_, e, now := discoveryFixture()
	p, err := e.Recommendations(context.Background(), 0, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(6 * time.Minute)
	if _, err = e.Recommendations(context.Background(), 0, p.NextCursor, 1); !errors.Is(err, domain.ErrExpired) {
		t.Fatal(err)
	}
	for _, raw := range []string{"!", "e30", EncodeCursor(domain.Cursor{Time: 1, ID: 1}, "discover")} {
		if _, err = e.Recommendations(context.Background(), 0, raw, 1); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("cursor %s %v", raw, err)
		}
	}
}

func TestRankedCursorRequiresInteriorPosition(t *testing.T) {
	for _, kind := range []string{"hot", "recommendations"} {
		t.Run(kind, func(t *testing.T) {
			r, e, now := discoveryFixture()
			e.cache.(*MemoryCache).now = e.cfg.Now
			r.hot = map[int64][]domain.Score{now.UnixMilli() / 60000: {{VideoID: 1, Score: 2}, {VideoID: 2, Score: 1}}}
			r.candidates = r.candidates[:2]
			read := e.Hot
			if kind == "recommendations" {
				read = e.Recommendations
			}
			first, err := read(t.Context(), 0, "", 1)
			var cursor rankCursor
			if err != nil || decodeOpaque(first.NextCursor, &cursor) != nil || cursor.Position != 1 {
				t.Fatal(first, err)
			}
			for _, field := range []string{"", `,"p":null`, `,"p":0`, `,"p":-1`, `,"p":2`, `,"p":3`} {
				wire := `{"v":1,"s":"` + cursor.Snapshot + `"` + field + `}`
				if _, err := read(t.Context(), 0, base64.RawURLEncoding.EncodeToString([]byte(wire)), 1); !errors.Is(err, domain.ErrInvalid) {
					t.Errorf("cursor %s: %v", wire, err)
				}
			}
			delete(r.videos, 2)
			last, err := read(t.Context(), 0, first.NextCursor, 1)
			if err != nil || len(last.Items) != 0 || last.HasMore {
				t.Fatal(last, err)
			}
			r.hot, r.candidates = nil, nil
			*now = now.Add(10 * time.Minute)
			empty, err := read(t.Context(), 0, "", 1)
			if err != nil || len(empty.Items) != 0 || empty.HasMore {
				t.Fatal(empty, err)
			}
		})
	}
}

func TestDiscoverySourceReadsCountOnlyActualBatches(t *testing.T) {
	r, e, _ := discoveryFixture()
	e.cache.(*MemoryCache).now = e.cfg.Now
	var recommendations, searches int
	e.cfg.OnSourceRead = func(category string, _ time.Duration, err error) {
		switch category {
		case "recommendation":
			recommendations++
		case "search":
			searches++
		}
	}
	for _, tc := range []struct {
		viewer int64
		reads  int
	}{{0, 1}, {0, 1}, {9, 2}} {
		viewer := tc.viewer
		first, err := e.Recommendations(t.Context(), viewer, "", 1)
		if err != nil || !first.HasMore {
			t.Fatal(first, err)
		}
		if _, err := e.Recommendations(t.Context(), viewer, first.NextCursor, 1); err != nil {
			t.Fatal(err)
		}
		if recommendations != tc.reads {
			t.Errorf("viewer %d: got %d ranking reads, want %d", viewer, recommendations, tc.reads)
		}
	}
	// Two deleted matches force another source batch in the same request.
	delete(r.videos, 1)
	delete(r.videos, 2)
	page, err := e.Search(t.Context(), 0, "原创", "", 1)
	if err != nil || len(page.Items) != 1 || searches != 2 {
		t.Fatalf("page=%+v err=%v search batches=%d", page, err, searches)
	}
}

func TestSearchCursorIsQueryBoundAndDeletionCannotEndPageEarly(t *testing.T) {
	r, e, _ := discoveryFixture()
	delete(r.videos, 1)
	first, err := e.Search(context.Background(), 0, "原创", "", 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].Video.ID != 2 || !first.HasMore {
		t.Fatalf("page %+v %v", first, err)
	}
	if _, err = e.Search(context.Background(), 0, "其他", first.NextCursor, 1); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("wrong query accepted %v", err)
	}
	last, err := e.Search(context.Background(), 0, "原创", first.NextCursor, 1)
	if err != nil || len(last.Items) != 1 || last.Items[0].Video.ID != 3 || last.HasMore {
		t.Fatalf("last %+v %v", last, err)
	}
}

func TestGuestRankingReusedWithoutLeakingOrRevivingDeletedWorks(t *testing.T) {
	r, e, now := discoveryFixture()
	e.cache.(*MemoryCache).now = e.cfg.Now
	ctx := t.Context()
	first, err := e.Recommendations(ctx, 0, "", 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].Video.ID != 1 {
		t.Fatal(first, err)
	}
	r.candidates = nil
	delete(r.videos, 1)
	guest, err := e.Recommendations(ctx, 0, "", 1)
	if err != nil || len(guest.Items) != 1 || guest.Items[0].Video.ID != 3 {
		t.Fatal(guest, err)
	}
	viewer, err := e.Recommendations(ctx, 9, "", 1)
	if err != nil || len(viewer.Items) != 0 {
		t.Fatal(viewer, err)
	}
	*now = now.Add(10 * time.Second)
	refreshed, err := e.Recommendations(ctx, 0, "", 1)
	if err != nil || len(refreshed.Items) != 0 {
		t.Fatal(refreshed, err)
	}
}

func TestRecommendationSnapshotFallback(t *testing.T) {
	_, engine, _ := discoveryFixture()
	ctx := t.Context()
	first, err := engine.Recommendations(ctx, 9, "", 1)
	if err != nil || !first.HasMore {
		t.Fatal(first, err)
	}
	var cursor rankCursor
	if err = decodeOpaque(first.NextCursor, &cursor); err != nil {
		t.Fatal(err)
	}
	key := "recommend:snapshot:" + cursor.Snapshot
	for _, data := range []string{"{", `{"id":"` + cursor.Snapshot + `","viewer":9,"ids":[1,2,2],"expires_at":9999999999999}`} {
		if err = engine.cache.Set(ctx, key, []byte(data), time.Minute); err != nil {
			t.Fatal(err)
		}
		page, err := engine.Recommendations(ctx, 9, first.NextCursor, 1)
		if err != nil || len(page.Items) != 1 || page.Items[0].Video.ID != 3 {
			t.Errorf("local fallback: %+v %v", page, err)
		}
		if _, err = engine.Recommendations(ctx, 8, first.NextCursor, 1); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("wrong viewer: %v", err)
		}
	}
	if err = engine.local.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Recommendations(ctx, 9, first.NextCursor, 1); !errors.Is(err, domain.ErrExpired) {
		t.Fatalf("expected expired cursor, got %v", err)
	}
}

type batchCountingRepo struct {
	*discoveryTestRepo
	reads int
}

func (r *batchCountingRepo) Videos(ctx context.Context, ids []int64) ([]domain.Video, error) {
	r.reads++
	return r.testRepo.Videos(ctx, ids)
}

func TestSparseRankedPagination(t *testing.T) {
	for _, kind := range []string{"hot", "recommendations"} {
		t.Run(kind, func(t *testing.T) {
			repo, engine, now := discoveryFixture()
			r := &batchCountingRepo{discoveryTestRepo: repo}
			engine.repo = r
			r.videos = map[int64]domain.Video{}
			r.candidates = nil
			var scores []domain.Score
			for id := int64(1); id <= 1000; id++ {
				v := video(id, id+1, 1001-id)
				score := float64(1001 - id)
				scores = append(scores, domain.Score{VideoID: id, Score: score})
				r.candidates = append(r.candidates, domain.RecommendationCandidate{Video: v, Score: score})
				if id == 1 || id == 999 || id == 1000 {
					r.videos[id] = v
				}
			}
			r.hot = map[int64][]domain.Score{now.UnixMilli() / 60000: scores}
			read := engine.Hot
			if kind == "recommendations" {
				read = engine.Recommendations
			}
			cursor := ""
			for _, id := range []int64{1, 999, 1000} {
				page, err := read(t.Context(), 0, cursor, 1)
				if err != nil || len(page.Items) != 1 || page.Items[0].Video.ID != id || page.HasMore != (id != 1000) {
					t.Fatal(page, err)
				}
				cursor = page.NextCursor
			}
			t.Logf("live video batches: %d", r.reads)
			if r.reads > 20 {
				t.Fatalf("made %d live video reads for three small pages", r.reads)
			}
		})
	}
}
