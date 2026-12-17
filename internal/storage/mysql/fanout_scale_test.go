package mysql

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"strata/internal/domain"
	"strata/internal/feed"
)

// Opt-in: inserts 100k synthetic users. As with other integration tests the
// database must be disposable. Exercise the real task and its continuations.
func TestIntegrationFanoutScale(t *testing.T) {
	if os.Getenv("STRATA_SCALE_TEST") != "1" {
		t.Skip("set STRATA_SCALE_TEST=1 and STRATA_TEST_DSN for the scale fixture")
	}
	s := integrationStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `INSERT INTO users(username,display_name,password_hash,created_at)
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1000)
 SELECT CONCAT('scale',a.n,'_',b.n),'Viewer','fixture',1 FROM seq a JOIN seq b ON b.n<=100`)
	if err != nil {
		t.Fatal(err)
	}
	viewer := rowsCount(t, s, "SELECT MIN(id) FROM users")
	const threshold = 1000
	worker := feed.NewProcessor(s, nil, feed.Config{FanoutThreshold: threshold})
	for _, n := range []int{10, 999, 1000, 1001, 10000, 100000} {
		author, err := s.CreateUser(ctx, domain.User{Username: fmt.Sprintf("author%d", n), DisplayName: "Creator", PasswordHash: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.db.ExecContext(ctx, "INSERT INTO follows(follower_id,author_id,active,updated_at) SELECT id,?,TRUE,1 FROM users ORDER BY id LIMIT ?", author.ID, n)
		if err != nil {
			t.Fatal(err)
		}
		if rows, err := result.RowsAffected(); err != nil || rows != int64(n) {
			t.Fatalf("followers=%d err=%v", rows, err)
		}
		path := fmt.Sprintf("/media/%d/x.mp4", author.ID)
		fixtureMedia(t, s, author.ID, path)
		v, err := s.CreateVideo(ctx, domain.Video{AuthorID: author.ID, Title: "sample", MediaPath: path, PublishedAt: domain.NowMS(), CreatedAt: domain.NowMS()})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		tasks := 0
		for {
			events, err := s.ClaimOutboxTarget(ctx, "scale", "rabbit", 1, domain.NowMS()+30000)
			if err != nil {
				t.Fatal(err)
			}
			if len(events) == 0 {
				break
			}
			event := events[0]
			if event.Data.VideoID != v.ID || event.Type != "video.published" || tasks > n {
				t.Fatalf("unexpected continuation at %d", tasks)
			}
			if err := worker.Handle(ctx, event); err != nil {
				t.Fatal(err)
			}
			if err := s.AckOutbox(ctx, event.ID, "scale"); err != nil {
				t.Fatal(err)
			}
			tasks++
		}
		elapsed := time.Since(start)
		count := rowsCount(t, s, "SELECT COUNT(*) FROM feed_inbox WHERE video_id=?", v.ID)
		want := n
		if n >= threshold {
			want = 0
		}
		if count != int64(want) || tasks == 0 {
			t.Fatalf("followers=%d tasks=%d inbox=%d want=%d", n, tasks, count, want)
		}
		page, err := s.FollowingPage(ctx, viewer, domain.Cursor{}, 10)
		if err != nil || len(page) == 0 || page[0].ID != v.ID {
			t.Fatalf("missing newest video at %d followers: %v", n, err)
		}
		t.Logf("followers=%d inbox=%d tasks=%d elapsed=%v", n, count, tasks, elapsed)
	}
}
