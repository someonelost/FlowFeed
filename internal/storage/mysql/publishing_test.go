package mysql

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"flowfeed/internal/domain"
)

func TestIntegrationPublicationConcurrentReplayConflictAndDeletion(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	u, _, _ := fixtureUsersVideo(t, s)
	v := domain.Video{AuthorID: u.ID, Title: "independent publication", MediaPath: fmt.Sprintf("/media/%d/sample.mp4", u.ID)}
	fixtureMedia(t, s, u.ID, v.MediaPath)
	initialOutbox := rowsCount(t, s, "SELECT COUNT(*) FROM outbox")
	const clients = 8
	results := make(chan domain.Video, clients)
	errorsCh := make(chan error, clients)
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := s.CreateVideoOnce(ctx, v, "stable-publication")
			if err != nil {
				errorsCh <- err
				return
			}
			results <- result
		}()
	}
	wg.Wait()
	close(results)
	close(errorsCh)
	for err := range errorsCh {
		t.Errorf("concurrent publication: %v", err)
	}
	var published int64
	for result := range results {
		if published == 0 {
			published = result.ID
		}
		if result.ID != published || result.Status != "published" {
			t.Fatalf("different receipts: %+v want=%d", result, published)
		}
	}
	if t.Failed() || published == 0 {
		t.FailNow()
	}
	if n := rowsCount(t, s, `SELECT COUNT(*) FROM videos WHERE author_id=? AND title=?`, u.ID, v.Title); n != 1 {
		t.Fatalf("videos=%d", n)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM outbox") - initialOutbox; n != 1 {
		t.Fatalf("publication outbox=%d", n)
	}
	if n := rowsCount(t, s, `SELECT COUNT(*) FROM video_counts WHERE video_id=?`, published); n != 1 {
		t.Fatalf("counter rows=%d", n)
	}
	changed := v
	changed.Title = "a conflicting payload"
	if _, err := s.CreateVideoOnce(ctx, changed, "stable-publication"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflicting key: %v", err)
	}
	if err := s.DeleteVideo(ctx, published, u.ID); err != nil {
		t.Fatal(err)
	}
	outboxAfterDelete := rowsCount(t, s, "SELECT COUNT(*) FROM outbox")
	replay, err := s.CreateVideoOnce(ctx, v, "stable-publication")
	if err != nil || replay.ID != published || replay.Status != "deleted" {
		t.Fatalf("deleted replay=%+v err=%v", replay, err)
	}
	if rowsCount(t, s, "SELECT COUNT(*) FROM outbox") != outboxAfterDelete {
		t.Fatal("replay emitted another event")
	}
}
