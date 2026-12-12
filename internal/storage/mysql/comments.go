package mysql

import (
	"context"
	"database/sql"
	"flowfeed/internal/domain"
)

func (s *Store) CreateComment(ctx context.Context, c domain.Comment) (domain.Comment, error) {
	if c.AuthorID <= 0 || c.VideoID <= 0 || (c.RequestID != "" && !validRequestID(c.RequestID)) {
		return domain.Comment{}, domain.ErrInvalid
	}
	if c.CreatedAt == 0 {
		c.CreatedAt = domain.NowMS()
	}
	err := s.transact(ctx, func(tx *sql.Tx) error {
		v, err := readLockVideo(ctx, tx, c.VideoID)
		if err != nil {
			return err
		}
		if v.Status != "published" {
			return domain.ErrNotFound
		}
		var request any
		if c.RequestID != "" {
			request = c.RequestID
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO comments (video_id,author_id,body,created_at,request_id) VALUES (?,?,?,?,?)`, c.VideoID, c.AuthorID, c.Body, c.CreatedAt, request)
		if c.RequestID != "" && isDuplicate(err) {
			var old domain.Comment
			var deleted bool
			err = tx.QueryRowContext(ctx, `SELECT id,video_id,author_id,body,created_at,deleted FROM comments WHERE author_id=? AND request_id=?`, c.AuthorID, c.RequestID).
				Scan(&old.ID, &old.VideoID, &old.AuthorID, &old.Body, &old.CreatedAt, &deleted)
			if err != nil {
				return err
			}
			if deleted || old.VideoID != c.VideoID || old.Body != c.Body {
				return domain.ErrConflict
			}
			c = old
			return nil
		}
		if err != nil {
			return err
		}
		c.ID, err = r.LastInsertId()
		if err != nil {
			return err
		}
		events, err := mutationEvents("comment.created", domain.EventData{VideoID: c.VideoID, AuthorID: v.AuthorID, ActorID: c.AuthorID, Kind: "comment", Delta: 1, Active: true, PublishedAt: v.PublishedAt}, c.CreatedAt, true)
		if err != nil {
			return err
		}
		return enqueue(ctx, tx, events)
	})
	if err != nil {
		return domain.Comment{}, err
	}
	return c, nil
}
func (s *Store) Comments(ctx context.Context, video int64, before domain.Cursor, limit int) ([]domain.Comment, error) {
	if video <= 0 || !validPage(before, limit) {
		return nil, domain.ErrInvalid
	}
	q := `SELECT c.id,c.video_id,c.author_id,c.body,c.created_at FROM comments c JOIN videos v ON v.id=c.video_id AND v.status='published' WHERE c.video_id=? AND c.deleted=FALSE`
	args := []any{video}
	if before.Time > 0 {
		q += ` AND (c.created_at < ? OR (c.created_at = ? AND c.id < ?))`
		args = append(args, before.Time, before.Time, before.ID)
	}
	q += ` ORDER BY c.created_at DESC,c.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]domain.Comment, 0, limit)
	for rows.Next() {
		var c domain.Comment
		if err = rows.Scan(&c.ID, &c.VideoID, &c.AuthorID, &c.Body, &c.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}
func (s *Store) DeleteComment(ctx context.Context, id, actor int64) error {
	return s.transact(ctx, func(tx *sql.Tx) error {
		var c domain.Comment
		var deleted bool
		err := tx.QueryRowContext(ctx, `SELECT id,video_id,author_id,body,created_at,deleted FROM comments WHERE id=? FOR UPDATE`, id).Scan(&c.ID, &c.VideoID, &c.AuthorID, &c.Body, &c.CreatedAt, &deleted)
		if err != nil {
			return err
		}
		if c.AuthorID != actor {
			return domain.ErrForbidden
		}
		if deleted {
			return nil
		}
		v, err := readLockVideo(ctx, tx, c.VideoID)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE comments SET deleted=TRUE WHERE id=?`, id); err != nil {
			return err
		}
		events, err := mutationEvents("comment.deleted", domain.EventData{VideoID: c.VideoID, AuthorID: v.AuthorID, ActorID: actor, Kind: "comment", Delta: -1, Active: false, PublishedAt: v.PublishedAt}, domain.NowMS(), true)
		if err != nil {
			return err
		}
		return enqueue(ctx, tx, events)
	})
}

func (s *Store) Notifications(ctx context.Context, user, beforeID int64, limit int) ([]domain.Notification, error) {
	if user <= 0 || beforeID < 0 || limit <= 0 || limit > 1000 {
		return nil, domain.ErrInvalid
	}
	q := `SELECT id,user_id,actor_id,video_id,kind,is_read,created_at FROM notifications WHERE user_id=?`
	args := []any{user}
	if beforeID > 0 {
		q += ` AND id<?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]domain.Notification, 0, limit)
	for rows.Next() {
		var n domain.Notification
		if err = rows.Scan(&n.ID, &n.UserID, &n.ActorID, &n.VideoID, &n.Kind, &n.Read, &n.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, n)
	}
	return result, rows.Err()
}
func (s *Store) MarkNotificationsRead(ctx context.Context, user int64, ids []int64) error {
	if user <= 0 || len(ids) > 1000 {
		return domain.ErrInvalid
	}
	if len(ids) == 0 {
		return nil
	}
	args := []any{user}
	args = append(args, idArgs(ids)...)
	return s.markNotificationRead(ctx, user, `UPDATE notifications SET is_read=TRUE WHERE user_id=? AND is_read=FALSE AND id IN (`+placeholders(len(ids))+`)`, args...)
}
