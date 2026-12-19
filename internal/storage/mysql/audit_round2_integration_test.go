package mysql

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"strata/internal/domain"
)

type failResultRemoval struct{ domain.UploadFiles }

func (failResultRemoval) RemoveMedia(int64, string) error {
	return errors.New("simulated result removal failure")
}

func TestIntegrationUploadAbandonedAfterMergeCleanup(t *testing.T) {
	for _, action := range []string{"cancel", "expiry", "failed-removal"} {
		t.Run(action, func(t *testing.T) {
			s, service, files, owner, _, data, input := sqlUploadFixture(t)
			ctx := t.Context()
			u, err := service.CreateUpload(ctx, owner.ID, input, files)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = service.PutUploadPart(ctx, owner.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
				t.Fatal(err)
			}
			path, err := files.UploadResultPath(u)
			if err != nil {
				t.Fatal(err)
			}
			rollback := errors.New("rollback after rename")
			_, err = s.MutateUpload(ctx, owner.ID, u.ID, func(u *domain.Upload) error {
				if _, err := files.CompleteUpload(ctx, *u); err != nil {
					return err
				}
				return rollback
			})
			if !errors.Is(err, rollback) || !files.Exists(owner.ID, path) || rowsCount(t, s, "SELECT COUNT(*) FROM media_assets") != 0 {
				t.Fatalf("expected filesystem-only completion: %v", err)
			}
			switch action {
			case "failed-removal":
				if err = service.CancelUpload(ctx, owner.ID, u.ID, u.CreatedAt, failResultRemoval{files}); err == nil {
					t.Fatal("failed removal was swallowed")
				}
				current, err := s.Upload(ctx, owner.ID, u.ID)
				if err != nil || current.Status != "cancelling" || !files.Exists(owner.ID, path) || rowsCount(t, s, "SELECT used_bytes FROM media_budget WHERE singleton=1") != int64(len(data)) {
					t.Fatalf("cleanup failure did not retain reservation: %+v %v", current, err)
				}
				fallthrough
			case "cancel":
				for range 2 {
					if err = service.CancelUpload(ctx, owner.ID, u.ID, u.CreatedAt, files); err != nil {
						t.Fatal(err)
					}
				}
			case "expiry":
				if _, err = s.db.ExecContext(ctx, "UPDATE upload_sessions SET expires_at=1 WHERE id=?", u.ID); err != nil {
					t.Fatal(err)
				}
				if n, err := service.CleanupExpiredUploads(ctx, files, 10); err != nil || n != 1 {
					t.Fatalf("cleanup %d %v", n, err)
				}
			}
			if files.Exists(owner.ID, path) || rowsCount(t, s, "SELECT used_bytes FROM media_budget WHERE singleton=1") != 0 ||
				rowsCount(t, s, "SELECT COALESCE(SUM(used_bytes), 0) FROM media_usage") != 0 || rowsCount(t, s, "SELECT COUNT(*) FROM upload_parts") != 0 {
				t.Fatal("abandoned upload still owns media, parts, or quota")
			}
		})
	}
}

func TestIntegrationUploadMergeDoesNotHoldGlobalBudget(t *testing.T) {
	_, service, files, owner, other, data, input := sqlUploadFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	u, err := service.CreateUpload(ctx, owner.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.PutUploadPart(ctx, owner.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	wrapper := pausedMerge{files, entered, release}
	done := make(chan error, 1)
	go func() { _, err := service.CompleteUpload(ctx, owner.ID, u.ID, wrapper); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("merge did not begin")
	}
	admitCtx, stop := context.WithTimeout(ctx, time.Second)
	_, admitErr := service.CreateUpload(admitCtx, other.ID, input, files)
	stop()
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if admitErr != nil {
		t.Fatalf("unrelated account admission blocked by merge: %v", admitErr)
	}
}

type pausedMerge struct {
	domain.UploadFiles
	entered, release chan struct{}
}

func (f pausedMerge) CompleteUpload(ctx context.Context, u domain.Upload) (string, error) {
	close(f.entered)
	select {
	case <-f.release:
		return f.UploadFiles.CompleteUpload(ctx, u)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestIntegrationUnverifiableOutboxDoesNotBlockTarget(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	first := domain.Event{ID: "a-invalid", Type: "video.published", Target: "rabbit", OccurredAt: domain.NowMS()}
	second := first
	second.ID = "b-valid"
	if err := s.Enqueue(ctx, []domain.Event{first, second}); err != nil {
		t.Fatal(err)
	}
	const bad = `{"id":"a-invalid","type":"video.published","data":"invalid"}`
	if _, err := s.db.ExecContext(ctx, "UPDATE outbox SET payload=?,next_at=1 WHERE id=?", bad, first.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		got, err := s.ClaimOutboxTarget(ctx, "fixture", "rabbit", 1, domain.NowMS()+30000)
		if err != nil || (i == 0 && len(got) != 0) || (i == 1 && (len(got) != 1 || got[0].ID != second.ID)) {
			t.Fatalf("step %d: %+v %v", i, got, err)
		}
	}
	if err := s.AckOutbox(ctx, second.ID, "fixture"); err != nil {
		t.Fatal(err)
	}
	if rowsCount(t, s, `SELECT COUNT(*) FROM outbox WHERE id=? AND terminal=TRUE AND attempts=0 AND lease_until=0 AND last_error LIKE 'payload requires review:%' AND JSON_EXTRACT(payload,'$.data')='invalid'`, first.ID) != 1 {
		t.Fatal("invalid payload or diagnostics missing")
	}
	if preview, err := s.RecoverOutbox(ctx, first.ID, "rabbit", "", "", false); err != nil || preview.State != "invalid_payload" {
		t.Fatal(preview, err)
	}
	if _, err := s.RecoverOutbox(ctx, first.ID, "rabbit", "audit", "verify fixture", true); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("invalid payload requeued: %v", err)
	}
}

func TestIntegrationBehaviorContributionUsesServerWindow(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	_, who, video := fixtureUsersVideo(t, s)
	window := time.Now().UTC().Truncate(30 * time.Minute)
	at := window.Add(-29 * time.Minute)
	for i, fixture := range []struct {
		kind               string
		duration           int64
		reported, accepted time.Time
	}{
		{"view", 0, at, at},
		{"view", 0, at.Add(31 * time.Minute), at},
		{"watch", 30000, at, at},
		{"watch", 30000, at.Add(31 * time.Minute), at},
		{"view", 0, at, window},
		{"watch", 5000, at, window},
	} {
		report := domain.Behavior{ID: fmt.Sprintf("round-two-%d", i), ActorID: who.ID, VideoID: video.ID, Kind: fixture.kind, Duration: fixture.duration, OccurredAt: fixture.reported.UnixMilli()}
		if err := s.RecordBehavior(ctx, report); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("behavior:%d:%s", who.ID, report.ID)
		if _, err := s.db.ExecContext(ctx, "UPDATE behavior_requests SET created_at=? WHERE id=?", fixture.accepted.UnixMilli(), id); err != nil {
			t.Fatal(err)
		}
		e, ok := decodeOutbox(retentionPayload(t, s, id), id, "kafka", "behavior.recorded", report.OccurredAt)
		if !ok {
			t.Fatal("invalid fixture outbox")
		}
		for range 2 {
			if err := s.ApplyBehavior(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
	}
	scores, err := s.HotScores(ctx, at.Add(-time.Minute).UnixMilli(), window.Add(time.Hour).UnixMilli(), 1)
	if err != nil || len(scores) != 1 || scores[0].Score != 9 || rowsCount(t, s, "SELECT views FROM video_counts WHERE video_id=?", video.ID) != 2 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM behavior_events") != 6 || rowsCount(t, s, "SELECT COUNT(*) FROM behavior_contribution_windows") != 4 {
		t.Fatalf("raw telemetry, effective counts or heat diverged: %+v %v", scores, err)
	}
}

func TestIntegrationInboxBatchKeepsAuthorityAndAtomicity(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, actor, v := fixtureUsersVideo(t, s)
	item := domain.InboxItem{UserID: actor.ID, VideoID: v.ID, AuthorID: actor.ID, PublishedAt: 1}
	for range 2 {
		if err := s.AppendInbox(ctx, []domain.InboxItem{item, item, {UserID: actor.ID, VideoID: v.ID + 100000}}); err != nil {
			t.Fatal(err)
		}
	}
	if rowsCount(t, s, "SELECT COUNT(*) FROM feed_inbox") != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM feed_inbox WHERE user_id=? AND video_id=? AND author_id=? AND published_at=?", actor.ID, v.ID, author.ID, v.PublishedAt) != 1 {
		t.Fatal("duplicate or caller-supplied metadata persisted")
	}
	if err := s.AppendInbox(ctx, []domain.InboxItem{{UserID: author.ID, VideoID: v.ID}, {UserID: actor.ID + 100000, VideoID: v.ID}}); err == nil ||
		rowsCount(t, s, "SELECT COUNT(*) FROM feed_inbox") != 1 {
		t.Fatalf("invalid recipient failed to roll back whole batch: %v", err)
	}
}
