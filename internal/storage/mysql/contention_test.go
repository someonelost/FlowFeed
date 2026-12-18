package mysql

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"strata/internal/domain"
)

// Opt in only on a dedicated instance: InnoDB lock counters are server-wide.
// Measure the real repository transactions, excluding media decoding and brokers.
func TestIntegrationContentionProfile(t *testing.T) {
	if os.Getenv("STRATA_TEST_PROFILE") != "1" {
		t.Skip("set STRATA_TEST_PROFILE=1 on an isolated MySQL server")
	}
	s := integrationStore(t)
	ctx := t.Context()
	author, viewer, seed := fixtureUsersVideo(t, s)
	const waitCount = "SHOW GLOBAL STATUS LIKE 'Innodb_row_lock_waits'"
	const waitTime = "SHOW GLOBAL STATUS LIKE 'Innodb_row_lock_time'"
	status := func(query string) int64 {
		var key string
		var n int64
		if err := s.db.QueryRowContext(ctx, query).Scan(&key, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const samples = 128
	measure := func(name string, parallel int, op func(int, int) error) {
		waits, ms := status(waitCount), status(waitTime)
		var durations [samples]time.Duration
		var wg sync.WaitGroup
		start := time.Now()
		for lane := range parallel {
			wg.Go(func() {
				for i := lane; i < samples; i += parallel {
					at := time.Now()
					if err := op(lane, i); err != nil {
						t.Errorf("%s: %v", name, err)
						return
					}
					durations[i] = time.Since(at)
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		if t.Failed() {
			t.FailNow()
		}
		slices.Sort(durations[:])
		t.Logf("%s workers=%d n=%d elapsed=%v p50=%v p95=%v p99=%v lock_waits=%d lock_ms=%d",
			name, parallel, samples, elapsed, durations[63], durations[121], durations[126],
			status(waitCount)-waits, status(waitTime)-ms)
	}

	// Each lane owns a different video and asset so their row locks do not overlap.
	var videos [8]domain.Video
	for i := range videos {
		path := fmt.Sprintf("/media/%d/lane-%d.mp4", author.ID, i)
		fixtureMedia(t, s, author.ID, path)
		v, err := s.CreateVideo(ctx, domain.Video{AuthorID: author.ID, MediaPath: path, Title: "lane"})
		if err != nil {
			t.Fatal(err)
		}
		videos[i] = v
	}
	for _, workers := range []int{1, len(videos)} {
		measure("heat", workers, func(lane, i int) error {
			_, err := s.ApplyBehaviorProjection(ctx, domain.Event{
				ID: fmt.Sprintf("heat-%d-%d", workers, i), Type: "behavior.recorded", OccurredAt: domain.NowMS(),
				Data: domain.EventData{ActorID: viewer.ID, VideoID: videos[lane].ID, Kind: "like", Delta: 1},
			})
			return err
		})
		measure("publish", workers, func(lane, i int) error {
			_, err := s.CreateVideoOnce(ctx, videos[lane], fmt.Sprintf("publish-%d-%d", workers, i))
			return err
		})
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO videos(author_id,title,media_path,published_at,created_at)
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<512)
 SELECT ?, IF(n=1,'recent rare','recent'), ?, ?, ? FROM seq JOIN (SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4) x`,
		author.ID, seed.MediaPath, domain.NowMS()+1000, seed.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	for term, want := range map[string]int{"recent": 13, "rare": 4, "absent": 0} {
		measure(term, 1, func(_, _ int) error {
			rows, next, err := s.SearchVideos(ctx, term, domain.Cursor{}, 13)
			if err != nil || len(rows) != want || next.ID == 0 {
				return fmt.Errorf("rows=%d boundary=%v err=%v", len(rows), next, err)
			}
			return nil
		})
	}
}
