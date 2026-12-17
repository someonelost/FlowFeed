package core

import (
	"context"
	"testing"

	"strata/internal/domain"
)

type commentPageStore struct {
	domain.RequestStore
	rows  []domain.Comment
	ids   []int64
	limit int
}

func (r *commentPageStore) Comments(_ context.Context, _ int64, _ domain.Cursor, limit int) ([]domain.Comment, error) {
	r.limit = limit
	return r.rows, nil
}
func (r *commentPageStore) Users(_ context.Context, ids []int64) (map[int64]domain.User, error) {
	r.ids = ids
	return map[int64]domain.User{7: {ID: 7, PasswordHash: "private"}, 9: {ID: 9}}, nil
}

func TestListCommentsLimitsPublicAuthorsToPage(t *testing.T) {
	r := &commentPageStore{rows: []domain.Comment{{AuthorID: 7}, {AuthorID: 7}, {AuthorID: 9}}}
	s := New(r, Config{})
	rows, authors, more, err := s.ListComments(t.Context(), 1, domain.Cursor{}, 2)
	if err != nil || !more || len(rows) != 2 || r.limit != 3 || len(r.ids) != 1 || r.ids[0] != 7 || len(authors) != 1 || authors[7].ID != 7 || authors[7].PasswordHash != "" {
		t.Fatal(rows, authors, more, r.ids, err)
	}
	r.rows = nil
	r.ids = nil
	rows, authors, more, err = s.ListComments(t.Context(), 1, domain.Cursor{}, 1)
	if err != nil || more || rows == nil || authors == nil || r.ids != nil {
		t.Fatal("empty page must use [] and {} without a lookup")
	}
}
