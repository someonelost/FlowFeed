package mysql

import (
	"context"
	"database/sql"
	"flowfeed/internal/domain"
	"log/slog"
	"unicode/utf8"
)

func (s *Store) Enqueue(ctx context.Context, events []domain.Event) error {
	if len(events) > 1000 {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error { return enqueue(ctx, tx, events) })
}
func (s *Store) ClaimOutbox(ctx context.Context, owner string, limit int, leaseUntil int64) ([]domain.Event, error) {
	return s.claimOutbox(ctx, owner, "", limit, leaseUntil)
}

var _ domain.TargetOutboxRepository = (*Store)(nil)

// ClaimOutboxTarget never leases work for the other broker. The unrestricted
// ClaimOutbox method remains available for existing repository consumers.
func (s *Store) ClaimOutboxTarget(ctx context.Context, owner, target string, limit int, leaseUntil int64) ([]domain.Event, error) {
	if target != "rabbit" && target != "kafka" {
		return nil, domain.ErrInvalid
	}
	return s.claimOutbox(ctx, owner, target, limit, leaseUntil)
}

func (s *Store) claimOutbox(ctx context.Context, owner, target string, limit int, leaseUntil int64) ([]domain.Event, error) {
	now := domain.NowMS()
	if owner == "" || len(owner) > 96 || limit <= 0 || limit > 1000 || leaseUntil <= now {
		return nil, domain.ErrInvalid
	}
	result := make([]domain.Event, 0, limit)
	type skippedEvent struct{ id, target string }
	var skipped []skippedEvent
	err := s.transact(ctx, func(tx *sql.Tx) error {
		query, args := outboxClaimSQL(target, now, limit)
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, rowTarget, kind string
			var payload []byte
			var attempts int
			var at int64
			if err = rows.Scan(&id, &rowTarget, &kind, &at, &payload, &attempts); err != nil {
				rows.Close()
				return err
			}
			e, valid := decodeOutbox(payload, id, rowTarget, kind, at)
			if !valid {
				skipped = append(skipped, skippedEvent{id, rowTarget})
				continue
			}
			e.Attempts = attempts
			result = append(result, e)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, item := range skipped {
			if _, err = tx.ExecContext(ctx, `UPDATE outbox SET terminal=TRUE,lease_owner='',lease_until=0,last_error='payload requires review: cannot decode or match outbox metadata' WHERE id=?`, item.id); err != nil {
				return err
			}
		}
		for _, e := range result {
			if _, err = tx.ExecContext(ctx, `UPDATE outbox SET lease_owner=?,lease_until=? WHERE id=?`, owner, leaseUntil, e.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, item := range skipped {
		slog.Error("outbox payload quarantined for review", "event", item.id, "target", item.target)
	}
	return result, nil
}

func outboxClaimSQL(target string, now int64, limit int) (string, []any) {
	query := `SELECT id,target,event_type,created_at,payload,attempts FROM outbox`
	if target != "" {
		// The claim's lock footprint depends on reading in next_at/id order.
		// Cost-based selection of the legacy due index can add a filesort that
		// locks every candidate before LIMIT, starving other otherwise-free slots.
		// Migration 008 supplies this ordered target index; keep the legacy path
		// unrestricted for callers that intentionally claim across both targets.
		query += ` FORCE INDEX (ix_outbox_target_due)`
	}
	query += ` WHERE terminal=FALSE AND delivered_at IS NULL AND next_at<=? AND lease_until<=?`
	args := []any{now, now}
	if target != "" {
		query += ` AND target=?`
		args = append(args, target)
	}
	query += ` ORDER BY next_at,id LIMIT ? FOR UPDATE SKIP LOCKED`
	return query, append(args, limit)
}

func (s *Store) AckOutbox(ctx context.Context, id, owner string) error {
	now := domain.NowMS()
	r, err := s.db.ExecContext(ctx, `UPDATE outbox SET delivered_at=?,lease_owner='',lease_until=0,last_error='' WHERE id=? AND lease_owner=? AND lease_until>? AND delivered_at IS NULL AND terminal=FALSE`, now, id, owner, now)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrConflict
	}
	return nil
}
func (s *Store) FailOutbox(ctx context.Context, id, owner, message string, next int64) error {
	now := domain.NowMS()
	if next < now {
		next = now
	}
	if !utf8.ValidString(message) {
		message = "invalid error text"
	}
	runes := []rune(message)
	if len(runes) > 1000 {
		message = string(runes[:1000])
	}
	// In MySQL SET is evaluated left-to-right: compute terminal before increment.
	r, err := s.db.ExecContext(ctx, `UPDATE outbox SET terminal=(attempts>=11),attempts=attempts+1,next_at=?,last_error=?,lease_owner='',lease_until=0 WHERE id=? AND lease_owner=? AND lease_until>? AND delivered_at IS NULL AND terminal=FALSE`, next, message, id, owner, now)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrConflict
	}
	return nil
}

func consume(ctx context.Context, tx *sql.Tx, consumer, id string) (bool, error) {
	if id == "" || len(id) > 192 {
		return false, domain.ErrInvalid
	}
	// INSERT IGNORE is intentionally not used: only duplicate-key is a no-op;
	// truncation/encoding violations must fail instead of silently losing effects.
	_, err := tx.ExecContext(ctx, `INSERT INTO consumer_inbox (consumer,event_id,processed_at) VALUES (?,?,?)`, consumer, id, domain.NowMS())
	if isDuplicate(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
