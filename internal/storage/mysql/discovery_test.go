package mysql

import (
	"context"
	"fmt"
	"testing"

	"flowfeed/internal/domain"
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
	rows, err := s.SearchVideos(ctx, "%_!", domain.Cursor{}, 20)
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
	rows, err = s.SearchVideos(ctx, "sample", domain.Cursor{}, 20)
	if err != nil || len(rows) != 0 {
		t.Fatal("deleted item searchable", rows, err)
	}
}
