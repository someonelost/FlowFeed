package mysql

import (
	"context"
	"database/sql"

	"flowfeed/internal/domain"
)

var _ domain.AccountRepository = (*Store)(nil)

func lockAccountPassword(ctx context.Context, tx *sql.Tx, userID int64, expected string) error {
	var actual string
	if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id=? FOR UPDATE`, userID).Scan(&actual); err != nil {
		return mapError(err)
	}
	if expected != "" && actual != expected {
		return domain.ErrUnauthorized
	}
	return nil
}

// Locking the user before saving makes a login derived from an old password
// either precede revocation or fail after it. It cannot resurrect an old login.
func (s *Store) SaveSessionIfPassword(ctx context.Context, session domain.Session, expected string) error {
	if session.UserID <= 0 || len(session.TokenHash) != 64 || expected == "" || session.ExpiresAt <= domain.NowMS() {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockAccountPassword(ctx, tx, session.UserID, expected); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=? AND expires_at<=?`, session.UserID, domain.NowMS()); err != nil {
			return err
		}
		// Bound account session lists and old-session accumulation. The least
		// recently issued active session is evicted when creating session 21.
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, session.UserID).Scan(&count); err != nil {
			return err
		}
		if count >= 20 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=? ORDER BY expires_at,token_hash LIMIT ?`, session.UserID, count-19); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sessions (token_hash,user_id,expires_at) VALUES (?,?,?)`, session.TokenHash, session.UserID, session.ExpiresAt)
		return err
	})
}

func (s *Store) ChangePasswordAndRevoke(ctx context.Context, actor int64, expected, replacement string) error {
	if actor <= 0 || expected == "" || replacement == "" {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockAccountPassword(ctx, tx, actor, expected); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=?`, replacement, actor); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, actor)
		return err
	})
}

func (s *Store) AccountSessions(ctx context.Context, actor, now int64) ([]domain.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT token_hash,user_id,expires_at FROM sessions WHERE user_id=? AND expires_at>? ORDER BY expires_at DESC,token_hash LIMIT 20`, actor, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Session{}
	for rows.Next() {
		var row domain.Session
		if err := rows.Scan(&row.TokenHash, &row.UserID, &row.ExpiresAt); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func (s *Store) RevokeAccountSessions(ctx context.Context, actor int64, keep string) error {
	if actor <= 0 {
		return domain.ErrInvalid
	}
	return s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockAccountPassword(ctx, tx, actor, ""); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, actor, keep)
		return err
	})
}
