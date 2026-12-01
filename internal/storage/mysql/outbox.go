package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"flowfeed/internal/domain"
	"fmt"
	"unicode/utf8"
)

func (s *Store) Enqueue(ctx context.Context, events []domain.Event) error {
	if len(events) > 1000 {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error { return enqueue(ctx, tx, events) })
}
func (s *Store) ClaimOutbox(ctx context.Context, owner string, limit int, leaseUntil int64) ([]domain.Event, error) {
	now := domain.NowMS()
	if owner == "" || len(owner) > 96 || limit <= 0 || limit > 1000 || leaseUntil <= now {
		return nil, domain.ErrInvalid
	}
	result := make([]domain.Event, 0, limit)
	err := s.transact(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,payload,attempts FROM outbox WHERE terminal=FALSE AND delivered_at IS NULL AND next_at<=? AND lease_until<=? ORDER BY next_at,id LIMIT ? FOR UPDATE SKIP LOCKED`, now, now, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var payload []byte
			var attempts int
			if err = rows.Scan(&id, &payload, &attempts); err != nil {
				rows.Close()
				return err
			}
			var e domain.Event
			if err = json.Unmarshal(payload, &e); err != nil {
				rows.Close()
				return fmt.Errorf("decode outbox %s: %w", id, err)
			}
			e.ID = id
			e.Attempts = attempts
			result = append(result, e)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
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
	return result, nil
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
