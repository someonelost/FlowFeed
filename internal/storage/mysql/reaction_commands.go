package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"strata/internal/domain"
)

var _ domain.ReactionCommands = (*Store)(nil)

const commandFields = "id,user_id,video_id,kind,active,version,status,intent_changed,requested_at,completed_at"

func scanCommand(row scanner) (domain.ReactionCommand, error) {
	var c domain.ReactionCommand
	err := row.Scan(&c.ID, &c.UserID, &c.VideoID, &c.Kind, &c.Active, &c.Version, &c.Status, &c.IntentChanged, &c.RequestedAt, &c.CompletedAt)
	return c, mapError(err)
}

func validRequestID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func (s *Store) ReactionCommand(ctx context.Context, actor int64, id string) (domain.ReactionCommand, error) {
	if actor <= 0 || len(id) < 1 || len(id) > 192 {
		return domain.ReactionCommand{}, domain.ErrInvalid
	}
	return scanCommand(s.db.QueryRowContext(ctx, "SELECT "+commandFields+" FROM reaction_commands WHERE id=? AND user_id=?", id, actor))
}

func (s *Store) AcceptReaction(ctx context.Context, kind string, actor, videoID int64, active bool, requestID string) (domain.ReactionCommand, error) {
	if actor <= 0 || videoID <= 0 || (kind != "like" && kind != "favorite") || !validRequestID(requestID) {
		return domain.ReactionCommand{}, domain.ErrInvalid
	}
	c := domain.ReactionCommand{ID: "reaction:" + strconv.FormatInt(actor, 10) + ":" + requestID, UserID: actor, VideoID: videoID, Kind: kind, Active: active, Status: "pending"}
	err := s.transact(ctx, func(tx *sql.Tx) error {
		// A lost acceptance response must remain recoverable after deletion or
		// a newer intent. Identity reuse with another payload is still a conflict.
		prior, err := scanCommand(tx.QueryRowContext(ctx, "SELECT "+commandFields+" FROM reaction_commands WHERE id=?", c.ID))
		if err == nil {
			if prior.UserID != actor || prior.VideoID != videoID || prior.Kind != kind || prior.Active != active {
				return domain.ErrConflict
			}
			c = prior
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		// All writers acquire video before intent, including the worker and deletion.
		v, err := readLockVideo(ctx, tx, videoID)
		if err != nil {
			return err
		}
		if v.Status != "published" {
			return domain.ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO reaction_intents (user_id,video_id,kind,active) VALUES (?,?,?,COALESCE((SELECT active FROM reactions WHERE user_id=? AND video_id=? AND kind=?),FALSE)) ON DUPLICATE KEY UPDATE user_id=user_id`, actor, videoID, kind, actor, videoID, kind)
		if err != nil {
			return err
		}
		var oldActive bool
		var oldID string
		var version int64
		if err = tx.QueryRowContext(ctx, `SELECT active,version,command_id FROM reaction_intents WHERE user_id=? AND video_id=? AND kind=? FOR UPDATE`, actor, videoID, kind).Scan(&oldActive, &version, &oldID); err != nil {
			return err
		}
		prior, err = scanCommand(tx.QueryRowContext(ctx, "SELECT "+commandFields+" FROM reaction_commands WHERE id=?", c.ID))
		if err == nil {
			if prior.UserID != actor || prior.VideoID != videoID || prior.Kind != kind || prior.Active != active {
				return domain.ErrConflict
			}
			c = prior
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		c.RequestedAt = domain.NowMS()
		c.Version = version + 1
		c.IntentChanged = oldActive != active
		if _, err = tx.ExecContext(ctx, `INSERT INTO reaction_commands (id,user_id,video_id,kind,active,version,status,intent_changed,requested_at) VALUES (?,?,?,?,?,?,?,?,?)`, c.ID, actor, videoID, kind, active, c.Version, c.Status, c.IntentChanged, c.RequestedAt); err != nil {
			return err
		}
		if oldID != "" {
			if _, err = tx.ExecContext(ctx, `UPDATE reaction_commands SET status='superseded',completed_at=GREATEST(requested_at,?) WHERE id=? AND status='pending'`, c.RequestedAt, oldID); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE reaction_intents SET active=?,version=?,command_id=? WHERE user_id=? AND video_id=? AND kind=?`, active, c.Version, c.ID, actor, videoID, kind); err != nil {
			return err
		}
		return enqueue(ctx, tx, []domain.Event{{ID: c.ID, Type: "reaction.requested", Target: "rabbit", OccurredAt: c.RequestedAt, Data: domain.EventData{ActorID: actor, VideoID: videoID, Kind: kind, Active: active}}})
	})
	if err != nil {
		return domain.ReactionCommand{}, err
	}
	return c, nil
}

func (s *Store) ApplyReactionCommand(ctx context.Context, e domain.Event) error {
	if e.Type != "reaction.requested" || e.ID == "" || len(e.ID) > 192 {
		return domain.ErrInvalid
	}
	// Lookup identifies the locking keys. The message cannot choose another actor.
	initial, err := scanCommand(s.db.QueryRowContext(ctx, "SELECT "+commandFields+" FROM reaction_commands WHERE id=?", e.ID))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrInvalid
		}
		return err
	}
	if e.Data.ActorID != initial.UserID || e.Data.VideoID != initial.VideoID || e.Data.Kind != initial.Kind || e.Data.Active != initial.Active || e.OccurredAt != initial.RequestedAt {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error {
		v, err := readLockVideo(ctx, tx, initial.VideoID)
		if err != nil {
			return err
		}
		var latest string
		var version int64
		if err = tx.QueryRowContext(ctx, `SELECT command_id,version FROM reaction_intents WHERE user_id=? AND video_id=? AND kind=? FOR UPDATE`, initial.UserID, initial.VideoID, initial.Kind).Scan(&latest, &version); err != nil {
			return err
		}
		c, err := scanCommand(tx.QueryRowContext(ctx, "SELECT "+commandFields+" FROM reaction_commands WHERE id=? FOR UPDATE", e.ID))
		if err != nil {
			return err
		}
		if c.Status != "pending" {
			return nil
		}
		status := "applied"
		if c.ID != latest || c.Version != version {
			status = "superseded"
		} else if v.Status != "published" {
			status = "rejected"
		}
		if status == "applied" {
			_, err = tx.ExecContext(ctx, `INSERT INTO reactions (user_id,video_id,kind,active,updated_at) VALUES (?,?,?,FALSE,?) ON DUPLICATE KEY UPDATE user_id=user_id`, c.UserID, c.VideoID, c.Kind, c.RequestedAt)
			if err != nil {
				return err
			}
			var current bool
			if err = tx.QueryRowContext(ctx, `SELECT active FROM reactions WHERE user_id=? AND video_id=? AND kind=? FOR UPDATE`, c.UserID, c.VideoID, c.Kind).Scan(&current); err != nil {
				return err
			}
			if current != c.Active {
				if _, err = tx.ExecContext(ctx, `UPDATE reactions SET active=?,updated_at=? WHERE user_id=? AND video_id=? AND kind=?`, c.Active, c.RequestedAt, c.UserID, c.VideoID, c.Kind); err != nil {
					return err
				}
				delta := int64(-1)
				if c.Active {
					delta = 1
				}
				data := domain.EventData{ActorID: c.UserID, VideoID: c.VideoID, AuthorID: v.AuthorID, Kind: c.Kind, Active: c.Active, Delta: delta, PublishedAt: v.PublishedAt}
				effects := []domain.Event{{ID: "effect:" + c.ID, Type: "reaction.changed", Target: "rabbit", OccurredAt: c.RequestedAt, Data: data}, {ID: "heat:" + c.ID, Type: "behavior.recorded", Target: "kafka", OccurredAt: c.RequestedAt, Data: data}}
				if err = enqueue(ctx, tx, effects); err != nil {
					return err
				}
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE reaction_commands SET status=?,completed_at=GREATEST(requested_at,?) WHERE id=?`, status, domain.NowMS(), c.ID)
		return err
	})
}
