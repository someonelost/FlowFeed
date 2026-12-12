package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"flowfeed/internal/domain"
)

type OutboxRecovery struct {
	EventID   string `json:"event_id"`
	Target    string `json:"target"`
	EventType string `json:"event_type"`
	Attempts  int    `json:"attempts"`
	State     string `json:"state"`
}

// RecoverOutbox previews or requeues one undelivered terminal event. Each
// recovery ID is idempotent even if the event reaches terminal again later.
func (s *Store) RecoverOutbox(ctx context.Context, id, target, recoveryID, reason string, apply bool) (OutboxRecovery, error) {
	result := OutboxRecovery{EventID: id, Target: target}
	if id == "" || len(id) > 192 || strings.ContainsFunc(id, func(r rune) bool { return r < 33 || r > 126 }) || (target != "rabbit" && target != "kafka") ||
		(apply && (!validRequestID(recoveryID) || strings.TrimSpace(reason) == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 500)) {
		return result, domain.ErrInvalid
	}
	err := s.maintenanceBatch(ctx, apply, func(ctx context.Context, tx *sql.Tx) error {
		var terminal bool
		var delivered sql.NullInt64
		var lease, created int64
		var payload []byte
		var lastError string
		query := `SELECT event_type,attempts,terminal,delivered_at,lease_until,payload,last_error,created_at FROM outbox WHERE id=? AND target=?`
		if apply {
			query += " FOR UPDATE"
		}
		if err := tx.QueryRowContext(ctx, query, id, target).Scan(&result.EventType, &result.Attempts, &terminal, &delivered, &lease, &payload, &lastError, &created); err != nil {
			return mapError(err)
		}
		if apply {
			var priorTarget, priorReason string
			err := tx.QueryRowContext(ctx, `SELECT target,reason FROM outbox_recoveries WHERE event_id=? AND recovery_id=?`, id, recoveryID).Scan(&priorTarget, &priorReason)
			if err == nil {
				if priorTarget != target || priorReason != reason {
					return domain.ErrConflict
				}
				result.State = "already_requeued"
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		now := domain.NowMS()
		if !terminal || delivered.Valid || lease > now {
			result.State = "not_terminal"
			if apply {
				return domain.ErrConflict
			}
			return nil
		}
		if _, ok := decodeOutbox(payload, id, target, result.EventType, created); !ok {
			result.State = "invalid_payload"
			if apply {
				return domain.ErrInvalid
			}
			return nil
		}
		result.State = "eligible"
		if !apply {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbox_recoveries (event_id,recovery_id,target,reason,prior_attempts,prior_error,recovered_at) VALUES (?,?,?,?,?,?,?)`, id, recoveryID, target, reason, result.Attempts, lastError, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET terminal=FALSE,attempts=0,next_at=?,lease_owner='',lease_until=0,last_error='' WHERE id=?`, now, id); err != nil {
			return err
		}
		result.State = "requeued"
		return nil
	})
	return result, err
}

func decodeOutbox(payload []byte, id, target, kind string, created int64) (domain.Event, bool) {
	var e domain.Event
	ok := strictJSON(payload, &e) && e.ID == id && e.Type == kind && kind != "" &&
		e.Target == target && (target == "rabbit" || target == "kafka") && e.OccurredAt == created && created > 0
	return e, ok
}
