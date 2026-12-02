package feed

import (
	"context"
	"errors"
	"testing"

	"flowfeed/internal/domain"
)

func TestDetailUsesViewerAndChecksDeletionAfterCaching(t *testing.T) {
	r := &testRepo{videos: map[int64]domain.Video{1: {ID: 1, AuthorID: 3, Status: "published"}}}
	e := New(r, NewMemoryCache(), Config{})
	liked, err := e.Detail(context.Background(), 9, 1)
	if err != nil || !liked.Reaction.Liked {
		t.Fatalf("viewer reaction: %+v %v", liked, err)
	}
	guest, err := e.Detail(context.Background(), 0, 1)
	if err != nil || guest.Reaction.Liked {
		t.Fatalf("guest must not inherit another viewer: %+v %v", guest, err)
	}
	delete(r.videos, 1)
	if _, err = e.Detail(context.Background(), 9, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cached deleted video leaked: %v", err)
	}
}
