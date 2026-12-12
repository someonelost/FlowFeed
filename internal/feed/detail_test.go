package feed

import (
	"context"
	"errors"
	"testing"

	"flowfeed/internal/domain"
)

func TestDetailUsesViewerAndChecksDeletionAfterCaching(t *testing.T) {
	v := video(1, 3, 100)
	r := &testRepo{videos: map[int64]domain.Video{1: v}, listed: []domain.Video{v}}
	e := New(r, NewMemoryCache(), Config{})
	liked, err := e.Detail(context.Background(), 9, 1)
	if err != nil || !liked.Reaction.Liked || !liked.Reaction.Following {
		t.Fatalf("viewer reaction: %+v %v", liked, err)
	}
	for _, viewer := range []int64{8, 9, 0} {
		page, err := e.Discover(context.Background(), viewer, "", 5)
		if err != nil || len(page.Items) != 1 || page.Items[0].Reaction.Following != (viewer == 9) {
			t.Fatalf("cached list for viewer %d: %+v %v", viewer, page, err)
		}
	}
	guest, err := e.Detail(context.Background(), 0, 1)
	if err != nil || guest.Reaction.Liked || guest.Reaction.Following {
		t.Fatalf("guest must not inherit another viewer: %+v %v", guest, err)
	}
	delete(r.videos, 1)
	if _, err = e.Detail(context.Background(), 9, 1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cached deleted video leaked: %v", err)
	}
}
