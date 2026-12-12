package mysql

import (
	"errors"
	"sync"
	"testing"

	"flowfeed/internal/core"
	"flowfeed/internal/domain"
)

func TestIntegrationDeleteRetriesAndCommentLostResponse(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	owner, other, v := fixtureUsersVideo(t, s)
	service := core.New(s, core.Config{})
	if err := service.DeleteVideo(ctx, other.ID, v.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	if err := service.DeleteVideo(ctx, owner.ID, v.ID+10000); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
	const clients = 4
	var wg sync.WaitGroup
	errs := make(chan error, clients)
	ids := make(chan int64, clients)
	for range clients {
		wg.Go(func() {
			c, err := service.CreateComment(ctx, other.ID, v.ID, "one message", "comment-once")
			errs <- err
			ids <- c.ID
		})
	}
	wg.Wait()
	close(errs)
	close(ids)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var id int64
	for got := range ids {
		if id > 0 && got != id {
			t.Fatal("different comment IDs")
		}
		id = got
	}
	if _, err := service.CreateComment(ctx, other.ID, v.ID, "edited message", "comment-once"); !errors.Is(err, domain.ErrConflict) {
		t.Fatal(err)
	}
	if id <= 0 || rowsCount(t, s, "SELECT COUNT(*) FROM comments") != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE event_type='comment.created'") != 1 {
		t.Fatal("duplicated comment or outbox")
	}
	errs = make(chan error, clients)
	for range clients {
		wg.Go(func() { errs <- service.DeleteVideo(ctx, owner.ID, v.ID) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := service.DeleteVideo(ctx, owner.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE event_type='video.deleted'"); n != 1 {
		t.Fatal("duplicated delete event", n)
	}
}
