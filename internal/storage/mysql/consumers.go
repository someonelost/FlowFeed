package mysql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strata/internal/domain"
	driver "github.com/go-sql-driver/mysql"
	"strconv"
	"strings"
	"time"
)

func isDuplicate(err error) bool {
	var e *driver.MySQLError
	return errors.As(err, &e) && e.Number == 1062
}
func (s *Store) ApplyCounter(ctx context.Context, e domain.Event) error {
	if e.Type != "reaction.changed" && e.Type != "comment.created" && e.Type != "comment.deleted" {
		return nil
	}
	column := ""
	switch e.Data.Kind {
	case "like":
		column = "likes"
	case "favorite":
		column = "favorites"
	case "comment":
		column = "comments"
	default:
		return domain.ErrInvalid
	}
	if e.Data.VideoID <= 0 || (e.Data.Delta != 1 && e.Data.Delta != -1) {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error {
		fresh, err := consume(ctx, tx, "counter", e.ID)
		if err != nil || !fresh {
			return err
		}
		// Counts are signed internally. A -1 may arrive before its +1; clamping here
		// would make final values wrong. Counts() clamps only the read representation.
		_, err = tx.ExecContext(ctx, `UPDATE video_counts SET `+column+`=`+column+`+? WHERE video_id=?`, e.Data.Delta, e.Data.VideoID)
		return err
	})
}
func (s *Store) ApplyNotification(ctx context.Context, e domain.Event) error {
	var user int64
	kind := ""
	switch e.Type {
	case "follow.changed":
		if e.Data.Active {
			user = e.Data.TargetID
			kind = "follow"
		}
	case "reaction.changed":
		if e.Data.Active && e.Data.Delta > 0 {
			user = e.Data.AuthorID
			kind = e.Data.Kind
		}
	case "comment.created":
		user = e.Data.AuthorID
		kind = "comment"
	}
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		fresh, err := consume(ctx, tx, "notification", e.ID)
		if err != nil || !fresh {
			return err
		}
		if user <= 0 || user == e.Data.ActorID || kind == "" {
			return nil
		}
		if err = lockRealtimeUsers(ctx, tx, user); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO notifications (user_id,actor_id,video_id,kind,created_at) VALUES (?,?,?,?,?)`, user, e.Data.ActorID, e.Data.VideoID, kind, e.OccurredAt)
		if err != nil {
			return err
		}
		if err = appendRealtimeLocked(ctx, tx, user, "notification", e.ID, e.OccurredAt); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err == nil && changed {
		s.wakeRealtime(ctx, user)
	}
	return err
}
func (s *Store) RecordBehavior(ctx context.Context, b domain.Behavior) error {
	if b.ActorID <= 0 || b.VideoID <= 0 || b.ID == "" || len(b.ID) > 128 || b.OccurredAt <= 0 {
		return domain.ErrInvalid
	}
	if b.Kind != "impression" && b.Kind != "view" && b.Kind != "watch" {
		return domain.ErrInvalid
	}
	if b.Duration < 0 || b.Duration > 300000 {
		return domain.ErrInvalid
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	payloadHash := hex.EncodeToString(sum[:])
	id := "behavior:" + strconv.FormatInt(b.ActorID, 10) + ":" + b.ID
	return s.transact(ctx, func(tx *sql.Tx) error {
		// Materialize idempotency row; duplicate requests must carry identical data.
		_, err := tx.ExecContext(ctx, `INSERT INTO behavior_requests (id,payload_hash,created_at) VALUES (?,?,?)`, id, payloadHash, domain.NowMS())
		if isDuplicate(err) {
			var old string
			if err = tx.QueryRowContext(ctx, `SELECT payload_hash FROM behavior_requests WHERE id=?`, id).Scan(&old); err != nil {
				return err
			}
			if old != payloadHash {
				return domain.ErrConflict
			}
			return nil
		}
		if err != nil {
			return err
		}
		v, err := readLockVideo(ctx, tx, b.VideoID)
		if err != nil {
			return err
		}
		if v.Status != "published" {
			return domain.ErrNotFound
		}
		event := domain.Event{ID: id, Type: "behavior.recorded", Target: "kafka", OccurredAt: b.OccurredAt, Data: domain.EventData{VideoID: b.VideoID, AuthorID: v.AuthorID, ActorID: b.ActorID, Kind: b.Kind, Duration: b.Duration, Delta: 1, PublishedAt: v.PublishedAt}}
		return enqueue(ctx, tx, []domain.Event{event})
	})
}
func (s *Store) ApplyBehavior(ctx context.Context, e domain.Event) error {
	_, err := s.ApplyBehaviorProjection(ctx, e)
	return err
}

func (s *Store) ApplyBehaviorProjection(ctx context.Context, e domain.Event) (domain.HeatUpdate, error) {
	update := domain.HeatUpdate{}
	if e.Type != "behavior.recorded" || e.Data.VideoID <= 0 || e.OccurredAt <= 0 {
		return update, domain.ErrInvalid
	}
	switch e.Data.Kind {
	case "impression", "view", "watch", "like", "favorite", "comment":
	default:
		return update, domain.ErrInvalid
	}
	if e.Data.Delta != 1 && e.Data.Delta != -1 {
		return update, domain.ErrInvalid
	}
	err := s.transact(ctx, func(tx *sql.Tx) error {
		v, err := readLockVideo(ctx, tx, e.Data.VideoID)
		if err != nil {
			return err
		}
		fresh, err := consume(ctx, tx, "behavior", e.ID)
		if err != nil || !fresh {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO behavior_events (event_id,video_id,actor_id,kind,duration_ms,delta,occurred_at,received_at) VALUES (?,?,?,?,?,?,?,?)`, e.ID, e.Data.VideoID, e.Data.ActorID, e.Data.Kind, e.Data.Duration, e.Data.Delta, e.OccurredAt, domain.NowMS())
		if err != nil {
			return err
		}
		heat := domain.HeatDelta(e)
		if heat == 0 || v.Status != "published" {
			return nil
		}
		if e.Data.Kind == "view" || e.Data.Kind == "watch" {
			eligible, err := takeBehaviorContribution(ctx, tx, e, domain.NowMS(), heat)
			if err != nil {
				return err
			}
			if !eligible {
				// Raw telemetry is still persisted. This did not change the
				// read model, so the cache version stays unchanged.
				return nil
			}
		}
		if heat != 0 {
			update.Minute = e.OccurredAt / 60000
			update.VideoID = e.Data.VideoID
			_, err = tx.ExecContext(ctx, `INSERT INTO heat_buckets (minute_ms,video_id,score) VALUES (?,?,?) ON DUPLICATE KEY UPDATE score=score+?`, update.Minute*60000, e.Data.VideoID, heat, heat)
			if err != nil {
				return err
			}
			if err = tx.QueryRowContext(ctx, `SELECT score FROM heat_buckets WHERE minute_ms=? AND video_id=?`, update.Minute*60000, e.Data.VideoID).Scan(&update.Score); err != nil {
				return err
			}
		}
		if e.Data.Kind == "view" {
			if _, err = tx.ExecContext(ctx, `UPDATE video_counts SET views=views+? WHERE video_id=?`, e.Data.Delta, e.Data.VideoID); err != nil {
				return err
			}
		}
		// Order actual projection changes. Skipped Redis writes remain detectable.
		if _, err = tx.ExecContext(ctx, `UPDATE heat_projection SET version=version+1 WHERE singleton=1`); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT version FROM heat_projection WHERE singleton=1`).Scan(&update.Version)
	})
	if err != nil {
		return domain.HeatUpdate{}, err
	}
	return update, nil
}

// Count at most the first positive view and watch per account/video/30-minute
// UTC ingestion window. A caller-supplied timestamp cannot choose the bucket
// for HTTP telemetry. Very old deliveries are retained as raw telemetry only.
func takeBehaviorContribution(ctx context.Context, tx *sql.Tx, e domain.Event, now int64, heat float64) (bool, error) {
	if e.Data.ActorID <= 0 || heat <= 0 {
		return false, nil
	}
	acceptedAt := e.OccurredAt
	if strings.HasPrefix(e.ID, "behavior:") {
		if err := tx.QueryRowContext(ctx, `SELECT created_at FROM behavior_requests WHERE id=?`, e.ID).Scan(&acceptedAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
	}
	if acceptedAt <= 0 || acceptedAt < now-(24*time.Hour).Milliseconds() {
		return false, nil
	}
	const window = int64(30 * time.Minute / time.Millisecond)
	_, err := tx.ExecContext(ctx, `INSERT INTO behavior_contribution_windows(window_start,actor_id,video_id,kind) VALUES (?,?,?,?)`,
		acceptedAt-acceptedAt%window, e.Data.ActorID, e.Data.VideoID, e.Data.Kind)
	if isDuplicate(err) {
		return false, nil
	}
	return err == nil, err
}
func (s *Store) HotScores(ctx context.Context, from, through int64, limit int) ([]domain.Score, error) {
	if from < 0 || through <= from || limit <= 0 || limit > 10000 {
		return nil, domain.ErrInvalid
	}
	// [from,through) are UTC minute starts, so 60 minute buckets stay 60 buckets.
	rows, err := s.db.QueryContext(ctx, `SELECT h.video_id,SUM(ROUND(h.score*5)) AS total FROM heat_buckets h JOIN videos v ON v.id=h.video_id AND v.status='published' WHERE h.minute_ms>=? AND h.minute_ms<? GROUP BY h.video_id HAVING total>0 ORDER BY total DESC,h.video_id DESC LIMIT ?`, from, through, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]domain.Score, 0, limit)
	for rows.Next() {
		var score domain.Score
		if err = rows.Scan(&score.VideoID, &score.Score); err != nil {
			return nil, err
		}
		score.Score /= 5
		result = append(result, score)
	}
	return result, rows.Err()
}
