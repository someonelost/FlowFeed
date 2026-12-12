package feed

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

type discoveryTestRepo struct {
	*testRepo
	candidates []domain.RecommendationCandidate
}

func (r *discoveryTestRepo) RecommendationCandidates(context.Context, int64, int64, int) ([]domain.RecommendationCandidate, error) {
	return append([]domain.RecommendationCandidate(nil), r.candidates...), nil
}
func (r *discoveryTestRepo) SearchVideos(ctx context.Context, q string, c domain.Cursor, n int) ([]domain.Video, error) {
	all, err := r.ListVideos(ctx, domain.VideoQuery{Before: c, Limit: 1000})
	if err != nil {
		return nil, err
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
	return out, nil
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
