package mysql

import (
	"context"
	"fmt"
	"testing"

	"strata/internal/domain"
	"strata/internal/feed"
)

func TestIntegrationDiscoveryLiteralSearchAndExposureExclusion(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, viewer, video := fixtureUsersVideo(t, s)
	fixtureMedia(t, s, author.ID, fmt.Sprintf("/media/%d/literal.mp4", author.ID))
	_, err := s.CreateVideo(ctx, domain.Video{AuthorID: author.ID, Title: "原创50%_!片", MediaPath: fmt.Sprintf("/media/%d/literal.mp4", author.ID)})
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := s.SearchVideos(ctx, "%_!", domain.Cursor{}, 20)
	if err != nil || len(rows) != 1 || rows[0].Title != "原创50%_!片" {
		t.Fatalf("literal search %+v %v", rows, err)
	}
	if _, err = s.SetFollow(ctx, viewer.ID, author.ID, true); err != nil {
		t.Fatal(err)
	}
	candidates, err := s.RecommendationCandidates(ctx, viewer.ID, domain.NowMS(), 1000)
	if err != nil || len(candidates) != 2 {
		t.Fatalf("candidates %+v %v", candidates, err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO behavior_events (event_id,video_id,actor_id,kind,duration_ms,delta,occurred_at,received_at) VALUES (?,?,?,'impression',0,1,?,?)`, "discovery-seen", video.ID, viewer.ID, domain.NowMS(), domain.NowMS())
	if err != nil {
		t.Fatal(err)
	}
	candidates, err = s.RecommendationCandidates(ctx, viewer.ID, domain.NowMS(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range candidates {
		if item.Video.ID == video.ID {
			t.Fatal("recently exposed item not excluded")
		}
	}
	guest, err := s.RecommendationCandidates(ctx, 0, domain.NowMS(), 1000)
	if err != nil || len(guest) != 2 {
		t.Fatal("viewer exposure contaminated guest", guest, err)
	}
	if err = s.DeleteVideo(ctx, video.ID, author.ID); err != nil {
		t.Fatal(err)
	}
	rows, _, err = s.SearchVideos(ctx, "sample", domain.Cursor{}, 20)
	if err != nil || len(rows) != 0 {
		t.Fatal("deleted item searchable", rows, err)
	}
}

func TestIntegrationDeepDiscoveryAndSearchContinuation(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, viewer, oldest := fixtureUsersVideo(t, s)
	// A tie on published_at exercises the ID part of both window boundaries.
	_, err := s.db.ExecContext(ctx, `INSERT INTO videos(author_id,title,media_path,published_at,created_at)
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<512)
 SELECT ?, 'recent', ?, ?, ? FROM seq JOIN (SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4) x`, author.ID, oldest.MediaPath, oldest.PublishedAt+1, oldest.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	now := domain.NowMS()
	_, err = s.db.ExecContext(ctx, `INSERT INTO behavior_events(event_id,video_id,actor_id,kind,duration_ms,delta,occurred_at,received_at)
 SELECT CONCAT('seen-',id),id,?,'impression',0,1,?,? FROM videos ORDER BY published_at DESC,id DESC LIMIT 1000`, viewer.ID, now, now)
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := s.RecommendationCandidates(ctx, viewer.ID, now, 1000)
	if err != nil || len(candidates) != 1000 {
		t.Fatalf("remaining=%d err=%v", len(candidates), err)
	}
	for _, c := range candidates {
		if c.Video.ID > oldest.ID+1048 {
			t.Fatalf("seen video %d", c.Video.ID)
		}
	}
	engine := feed.New(s, nil, feed.Config{})
	p, err := engine.Search(ctx, viewer.ID, "sample", "", 12)
	if err != nil || len(p.Items) != 0 || !p.HasMore || p.NextCursor == "" {
		t.Fatalf("first window %+v err=%v", p, err)
	}
	p, err = engine.Search(ctx, viewer.ID, "sample", p.NextCursor, 12)
	if err != nil || len(p.Items) != 1 || p.Items[0].Video.ID != oldest.ID || p.HasMore {
		t.Fatalf("continuation %+v err=%v", p, err)
	}
}
