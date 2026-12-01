package mysql

import (
	"context"
	"database/sql"
	"flowfeed/internal/domain"
)

const userFields = "id,username,display_name,bio,password_hash,role,created_at"

func scanUser(row scanner) (domain.User, error) {
	var u domain.User
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Bio, &u.PasswordHash, &u.Role, &u.CreatedAt)
	return u, mapError(err)
}
func (s *Store) CreateUser(ctx context.Context, u domain.User) (domain.User, error) {
	if u.CreatedAt == 0 {
		u.CreatedAt = domain.NowMS()
	}
	u.Role = "user"
	r, err := s.db.ExecContext(ctx, `INSERT INTO users (username,display_name,bio,password_hash,role,created_at) VALUES (?,?,?,?,?,?)`, u.Username, u.DisplayName, u.Bio, u.PasswordHash, u.Role, u.CreatedAt)
	if err != nil {
		return domain.User{}, mapError(err)
	}
	u.ID, err = r.LastInsertId()
	return u, err
}
func (s *Store) User(ctx context.Context, id int64) (domain.User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userFields+" FROM users WHERE id=?", id))
}
func (s *Store) UserByName(ctx context.Context, name string) (domain.User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userFields+" FROM users WHERE username=?", name))
}
func (s *Store) Users(ctx context.Context, ids []int64) (map[int64]domain.User, error) {
	result := make(map[int64]domain.User, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+userFields+" FROM users WHERE id IN ("+placeholders(len(ids))+")", idArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		u.PasswordHash = ""
		result[u.ID] = u
	}
	return result, rows.Err()
}
func (s *Store) UpdateProfile(ctx context.Context, id int64, name, bio string) error {
	r, err := s.db.ExecContext(ctx, `UPDATE users SET display_name=?,bio=? WHERE id=?`, name, bio, id)
	if err != nil {
		return mapError(err)
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = s.User(ctx, id)
	}
	return err
}
func (s *Store) SaveSession(ctx context.Context, se domain.Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash,user_id,expires_at) VALUES (?,?,?)`, se.TokenHash, se.UserID, se.ExpiresAt)
	return mapError(err)
}
func (s *Store) Session(ctx context.Context, hash string) (domain.Session, error) {
	var se domain.Session
	err := s.db.QueryRowContext(ctx, `SELECT token_hash,user_id,expires_at FROM sessions WHERE token_hash=?`, hash).Scan(&se.TokenHash, &se.UserID, &se.ExpiresAt)
	return se, mapError(err)
}
func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash=?`, hash)
	return err
}

func lockUsers(ctx context.Context, tx *sql.Tx, actor, target int64) error {
	if actor <= 0 || target <= 0 || actor == target {
		return domain.ErrInvalid
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM users WHERE id IN (?,?) ORDER BY id FOR SHARE`, actor, target)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if n != 2 {
		return domain.ErrNotFound
	}
	return nil
}
