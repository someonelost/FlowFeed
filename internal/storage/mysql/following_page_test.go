package mysql

import (
	"testing"

	"flowfeed/internal/domain"
	"flowfeed/internal/feed"
)

func TestIntegrationFollowingPageVisibilityAndDedup(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, viewer, video := fixtureUsersVideo(t, s)
	if _, err := s.SetFollow(ctx, viewer.ID, author.ID, true); err != nil {
		t.Fatal(err)
	}
	if active, err := s.Follows(ctx, viewer.ID, author.ID); err != nil || !active {
		t.Fatal(active, err)
	}
	check := func(cursor domain.Cursor, want int) {
		t.Helper()
		items, err := s.FollowingPage(ctx, viewer.ID, cursor, 10)
		if err != nil || len(items) != want || want > 0 && items[0].ID != video.ID {
			t.Fatalf("page=%+v err=%v", items, err)
		}
	}
	for threshold, want := range map[int64]bool{1: true, 2: false} {
		if pull, err := s.ShouldPull(ctx, author.ID, threshold); err != nil || pull != want {
			t.Fatal(threshold, pull, err)
		}
	}
	check(domain.Cursor{}, 0)
	if err := s.MarkPullAuthor(ctx, author.ID); err != nil {
		t.Fatal(err)
	}
	check(domain.Cursor{}, 1)
	if err := s.AppendInbox(ctx, []domain.InboxItem{{UserID: viewer.ID, VideoID: video.ID, AuthorID: author.ID, PublishedAt: video.PublishedAt}}); err != nil {
		t.Fatal(err)
	}
	check(domain.Cursor{}, 1)
	check(domain.Cursor{Time: video.PublishedAt, ID: video.ID}, 0)
	if pull, err := s.ShouldPull(ctx, author.ID, 10); err != nil || !pull {
		t.Fatal(pull, err)
	}
	if _, err := s.SetFollow(ctx, viewer.ID, author.ID, false); err != nil {
		t.Fatal(err)
	}
	check(domain.Cursor{}, 0)
}

func TestIntegrationRecommendationBeyondNewestWindow(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, viewer, older := fixtureUsersVideo(t, s)
	now := older.PublishedAt + 1001
	_, err := s.db.ExecContext(ctx, `INSERT INTO videos (author_id,title,media_path,published_at,created_at)
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<1000)
 SELECT ?, 'new', CONCAT('/media/new-',n,'.mp4'), ?+n, ?+n FROM seq`, viewer.ID, older.PublishedAt, older.PublishedAt)
	if err != nil {
		t.Fatal(err)
	}
	check := func(actor int64, wantOlder bool) {
		t.Helper()
		candidates, err := s.RecommendationCandidates(ctx, actor, now, 1000)
		if err != nil || len(candidates) != 1000 {
			t.Fatalf("size=%d err=%v", len(candidates), err)
		}
		seen := make(map[int64]bool)
		for _, c := range candidates {
			if seen[c.Video.ID] {
				t.Fatalf("duplicate %d", c.Video.ID)
			}
			seen[c.Video.ID] = true
		}
		if seen[older.ID] != wantOlder {
			t.Fatalf("actor=%d, older present=%t", actor, seen[older.ID])
		}
	}
	check(0, false)
	if _, err = s.SetFollow(ctx, viewer.ID, author.ID, true); err != nil {
		t.Fatal(err)
	}
	check(viewer.ID, true)
	if _, err = s.db.ExecContext(ctx, "INSERT INTO heat_buckets (minute_ms,video_id,score) VALUES (?,?,1)", now/60000*60000, older.ID); err != nil {
		t.Fatal(err)
	}
	check(0, true)
	check(viewer.ID, true)
}

func TestIntegrationHybridPageTiesAndUnfollow(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	a, viewer, first := fixtureUsersVideo(t, s)
	b, err := s.CreateUser(ctx, domain.User{Username: "pull", DisplayName: "Pull", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if _, err = s.SetFollow(ctx, viewer.ID, id, true); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.db.ExecContext(ctx, "INSERT INTO videos (author_id,title,media_path,published_at,created_at) VALUES (?,'tie','/media/b.mp4',?,?)", b.ID, first.PublishedAt, first.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	second, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.AppendInbox(ctx, []domain.InboxItem{{UserID: viewer.ID, VideoID: first.ID, AuthorID: a.ID, PublishedAt: first.PublishedAt}}); err != nil {
		t.Fatal(err)
	}
	if err = s.MarkPullAuthor(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	check := func(cursor domain.Cursor, id int64) {
		t.Helper()
		rows, err := s.FollowingPage(ctx, viewer.ID, cursor, 1)
		if err != nil || len(rows) != 1 || rows[0].ID != id {
			t.Fatal(rows, err)
		}
	}
	check(domain.Cursor{}, second)
	check(domain.Cursor{Time: first.PublishedAt, ID: second}, first.ID)
	if _, err = s.SetFollow(ctx, viewer.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	check(domain.Cursor{}, first.ID)
}

func TestIntegrationFollowingPromotionAndBackfill(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, viewer, first := fixtureUsersVideo(t, s)
	other, err := s.CreateUser(ctx, domain.User{Username: "extra", DisplayName: "Extra", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO videos(author_id,title,media_path,published_at,created_at)
        WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<59)
        SELECT ?,'older',?,?-n,?-n FROM seq`, author.ID, first.MediaPath, first.PublishedAt, first.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	cfg := feed.Config{FanoutThreshold: 2}
	engine := feed.New(s, nil, cfg)
	worker := feed.NewProcessor(s, engine, cfg)
	check := func(n int) {
		t.Helper()
		page, err := engine.Following(ctx, viewer.ID, "", 100)
		if err != nil || len(page.Items) != n || page.HasMore {
			t.Fatalf("want=%d got=%d more=%t err=%v", n, len(page.Items), page.HasMore, err)
		}
	}
	follow := func(id int64, active bool) {
		t.Helper()
		if _, err := s.SetFollow(ctx, id, author.ID, active); err != nil {
			t.Fatal(err)
		}
	}
	follow(viewer.ID, true)
	backfill := domain.Event{ID: "backfill", Type: "follow.changed", OccurredAt: domain.NowMS(), Data: domain.EventData{ActorID: viewer.ID, TargetID: author.ID, Active: true}}
	if err = worker.Handle(ctx, backfill); err != nil {
		t.Fatal(err)
	}
	check(50)
	follow(other.ID, true)
	check(50)
	follow(other.ID, false)
	check(50)
	follow(other.ID, true)
	published := domain.Event{ID: "promotion", Type: "video.published", OccurredAt: domain.NowMS(), Data: domain.EventData{AuthorID: author.ID, VideoID: first.ID}}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- worker.Handle(ctx, published) }()
	}
	for range 2 {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
	check(60)
	follow(other.ID, false)
	check(60)
	follow(viewer.ID, false)
	check(0)
	stats, err := s.InboxStats(ctx)
	if err != nil || stats["total"] != 50 || stats["inactive"] != 50 || stats["stale"] != 50 {
		t.Fatal(stats, err)
	}
}
