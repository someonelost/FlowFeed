package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"strata/internal/core"
	"strata/internal/domain"
	"strata/internal/feed"
)

type detailRepository struct {
	*httpRepository
	authorBatches int
}

func (r *detailRepository) Videos(ctx context.Context, ids []int64) ([]domain.Video, error) {
	result := []domain.Video{}
	for _, id := range ids {
		if v, ok := r.videos[id]; ok && v.Status == "published" {
			result = append(result, v)
		}
	}
	return result, nil
}
func (r *detailRepository) Users(ctx context.Context, ids []int64) (map[int64]domain.User, error) {
	r.authorBatches++
	result := map[int64]domain.User{}
	for _, id := range ids {
		result[id] = r.users[id]
	}
	return result, nil
}
func (r *detailRepository) Counts(context.Context, []int64) (map[int64]domain.Counts, error) {
	return map[int64]domain.Counts{42: {Likes: 3}}, nil
}
func (r *detailRepository) Reactions(context.Context, int64, []int64) (map[int64]domain.Reaction, error) {
	return map[int64]domain.Reaction{42: {Liked: true}}, nil
}
func (r *detailRepository) Comments(context.Context, int64, domain.Cursor, int) ([]domain.Comment, error) {
	return []domain.Comment{{ID: 1, AuthorID: 7, Body: "first"}, {ID: 2, AuthorID: 7, Body: "second"}}, nil
}

func TestDetailRouteVisibilityAndOptionalAuthentication(t *testing.T) {
	s, _, base, _ := testServer(t)
	r := &detailRepository{httpRepository: base}
	s.Repo = r
	s.Core = core.New(r, core.Config{})
	s.Feed = feed.New(r, feed.NewMemoryCache(), feed.Config{})
	h := s.Handler()
	response := request(h, "GET", "/api/v1/videos/42/card", "", "", "", false)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "private-hash") {
		t.Fatalf("guest detail: %d %s", response.Code, response.Body.String())
	}
	delete(base.videos, 42)
	if response = request(h, "GET", "/api/v1/videos/42/card", "", "", "", false); response.Code != 404 {
		t.Fatalf("deleted cached detail: %d", response.Code)
	}
	if response = request(h, "GET", "/api/v1/videos/43/card", "", "bad-token", "", false); response.Code != 401 {
		t.Fatalf("invalid credentials silently downgraded: %d", response.Code)
	}
}

func TestCommentAuthorsAreBatchedAndPublic(t *testing.T) {
	s, _, base, _ := testServer(t)
	r := &detailRepository{httpRepository: base}
	s.Repo = r
	s.Core = core.New(r, core.Config{})
	response := request(s.Handler(), "GET", "/api/v1/videos/42/comments", "", "", "", false)
	if response.Code != 200 || r.authorBatches != 1 {
		t.Fatalf("comment authors: status=%d batches=%d", response.Code, r.authorBatches)
	}
	var data struct {
		Authors map[string]domain.User `json:"authors"`
		Items   []domain.Comment       `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Items) != 2 || data.Authors["7"].DisplayName != "Owner" || strings.Contains(response.Body.String(), "private-hash") {
		t.Fatalf("comment payload: %s", response.Body.String())
	}
}
