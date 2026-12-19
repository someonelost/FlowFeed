package mysql

import (
	"context"
	"testing"
	"time"

	"strata/internal/domain"
)

func TestIntegrationHeatVersionAndSnapshotAtomic(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, actor, v := fixtureUsersVideo(t, s)
	before, err := s.HeatVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	exposure := domain.Event{ID: "projection-exposure", Type: "behavior.recorded", OccurredAt: now, Data: domain.EventData{ActorID: actor.ID, VideoID: v.ID, Kind: "impression", Delta: 1}}
	unchanged, err := s.ApplyBehaviorProjection(ctx, exposure)
	if err != nil || unchanged.Version != 0 || rowsCount(t, s, "SELECT COUNT(*) FROM behavior_events WHERE event_id=?", exposure.ID) != 1 {
		t.Fatalf("exposure projection: %+v %v", unchanged, err)
	}
	e := domain.Event{ID: "projection-atomic", Type: "behavior.recorded", OccurredAt: now, Data: domain.EventData{ActorID: actor.ID, VideoID: v.ID, Kind: "view", Delta: 1}}
	update, err := s.ApplyBehaviorProjection(ctx, e)
	if err != nil || update.Version != before+1 || update.Score != 1 {
		t.Fatal(update, err)
	}
	duplicate, err := s.ApplyBehaviorProjection(ctx, e)
	if err != nil || duplicate.Version != 0 {
		t.Fatal("duplicate projection increment", duplicate, err)
	}
	snap, err := s.HeatSnapshot(ctx, now/60000)
	if err != nil || snap.Version != update.Version || len(snap.Buckets[now/60000]) != 1 || snap.Buckets[now/60000][0].Score != 1 {
		t.Fatal(snap, err)
	}
	// Rejected validation must not change the projection version.
	e.ID = "projection-rejected"
	e.Data.Delta = 0
	if _, err = s.ApplyBehaviorProjection(ctx, e); err == nil {
		t.Fatal("invalid behavior accepted")
	}
	after, err := s.HeatVersion(ctx)
	if err != nil || after != update.Version {
		t.Fatal("rejected operation changed version", after, err)
	}
}

func TestIntegrationHeatRanksExactFifthsBeforeCandidateLimit(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, _, first := fixtureUsersVideo(t, s)
	// 99 higher scores leave one trending slot for a tie. A third video
	// cancels exactly and must not survive HAVING in the full ranking.
	_, err := s.db.ExecContext(ctx, `INSERT INTO videos(author_id,title,media_path,published_at,created_at)
 WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<101)
 SELECT ?, 'candidate', ?, ?, ? FROM seq`, author.ID, first.MediaPath, first.PublishedAt, first.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	now := domain.NowMS()
	at := now / 60000 * 60000
	_, err = s.db.ExecContext(ctx, `INSERT INTO heat_buckets(minute_ms,video_id,score)
 SELECT ?,id,1 FROM videos ORDER BY id DESC LIMIT 99`, at)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := first.ID, first.ID+1, first.ID+2
	_, err = s.db.ExecContext(ctx, `INSERT INTO heat_buckets(minute_ms,video_id,score) VALUES
 (?,?,.2),(?,?,.4),(?,?,.6),(?,?,.2),(?,?,.4),(?,?,-.6)`,
		at, a, at-60000, a, at, b, at, c, at-60000, c, at-120000, c)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.HotScores(ctx, at-120000, at+60000, 102)
	if err != nil || len(rows) != 101 || rows[99] != (domain.Score{VideoID: b, Score: .6}) || rows[100] != (domain.Score{VideoID: a, Score: .6}) {
		t.Fatalf("ranked %d rows: %v, err=%v", len(rows), rows, err)
	}
	candidates, err := s.RecommendationCandidates(ctx, 0, now, 100)
	if err != nil || len(candidates) != 100 || candidates[99].Video.ID != b {
		t.Fatalf("expected video %d in final trending slot, got %d candidates, err=%v", b, len(candidates), err)
	}
}

func TestIntegrationHeatSnapshotFiltersDeletedBeforeRankCap(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, _, live := fixtureUsersVideo(t, s)
	now := time.Now().UnixMilli()
	minute := now / 60000
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var first int64
	for i := 0; i < 1000; i++ {
		result, err := tx.ExecContext(ctx, `INSERT INTO videos (author_id,title,description,media_path,cover_path,status,published_at,created_at) VALUES (?,'deleted candidate','','/fixture','', 'published',?,?)`, author.ID, now, now)
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = id
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO heat_buckets (minute_ms,video_id,score) VALUES (?,?,100)`, minute*60000, id); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			if _, err = tx.ExecContext(ctx, `UPDATE videos SET status='deleted' WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO heat_buckets (minute_ms,video_id,score) VALUES (?,?,1)`, minute*60000, live.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	before, err := s.HeatVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteVideo(ctx, first, author.ID); err != nil {
		t.Fatal(err)
	}
	snap, err := s.HeatSnapshot(ctx, minute)
	if err != nil || snap.Version != before+1 || len(snap.Buckets[minute]) != 1 || snap.Buckets[minute][0].VideoID != live.ID {
		t.Fatal("deleted candidates survived projection before top limit", snap.Version, len(snap.Buckets[minute]), err)
	}
	// A behavior accepted before deletion may arrive later; it stays durable but
	// must not reinsert the deleted ID into the streaming projection.
	update, err := s.ApplyBehaviorProjection(ctx, domain.Event{ID: "late-deleted", Type: "behavior.recorded", OccurredAt: now, Data: domain.EventData{ActorID: author.ID, VideoID: first, Kind: "like", Delta: 1}})
	if err != nil || update.VideoID != 0 || update.Minute != 0 {
		t.Fatal("late event resurrects deleted candidate", update, err)
	}
}
