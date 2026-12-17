package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"strata/internal/domain"
)

const videoFields = "v.id,v.author_id,v.title,v.description,v.media_path,v.cover_path,v.status,v.published_at,v.created_at"

func scanVideo(row scanner) (domain.Video, error) {
	var v domain.Video
	err := row.Scan(&v.ID, &v.AuthorID, &v.Title, &v.Description, &v.MediaPath, &v.CoverPath, &v.Status, &v.PublishedAt, &v.CreatedAt)
	return v, mapError(err)
}

// Both paths are indexed. Compare bytes too: the database collation may fold
// case even on case-sensitive media volumes. Shared files stay live until the last deletion.
func (s *Store) PublicMedia(ctx context.Context, path string) (bool, error) {
	var public bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM videos WHERE media_path=? AND BINARY media_path=BINARY ? AND status='published')
        OR EXISTS(SELECT 1 FROM videos WHERE cover_path=? AND BINARY cover_path=BINARY ? AND status='published')`, path, path, path, path).Scan(&public)
	return public, err
}

func (s *Store) CreateVideo(ctx context.Context, v domain.Video) (domain.Video, error) {
	if v.AuthorID <= 0 {
		return domain.Video{}, domain.ErrInvalid
	}
	v.Status = "published"
	if v.CreatedAt == 0 {
		v.CreatedAt = domain.NowMS()
	}
	if v.PublishedAt == 0 {
		v.PublishedAt = v.CreatedAt
	}
	if s.videoProbe != nil {
		if err := s.videoProbe(ctx, v.AuthorID, v.MediaPath); err != nil {
			return domain.Video{}, err
		}
	}
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		return s.insertPublishedVideo(ctx, tx, &v)
	})
	if err != nil {
		return domain.Video{}, err
	}
	return v, nil
}

// insertPublishedVideo is shared by ordinary and idempotent publication so the
// video, counters and outbox always obey the same transaction boundary.
func (s *Store) insertPublishedVideo(ctx context.Context, tx *sql.Tx, v *domain.Video) error {
	if err := s.protectPublicationMedia(ctx, tx, *v); err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO videos (author_id,title,description,media_path,cover_path,status,published_at,created_at) VALUES (?,?,?,?,?,?,?,?)`, v.AuthorID, v.Title, v.Description, v.MediaPath, v.CoverPath, v.Status, v.PublishedAt, v.CreatedAt)
	if err != nil {
		return err
	}
	v.ID, err = r.LastInsertId()
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO video_counts (video_id) VALUES (?)`, v.ID); err != nil {
		return err
	}
	events, err := mutationEvents("video.published", domain.EventData{VideoID: v.ID, AuthorID: v.AuthorID, ActorID: v.AuthorID, PublishedAt: v.PublishedAt}, v.CreatedAt, false)
	if err != nil {
		return err
	}
	return enqueue(ctx, tx, events)
}
func (s *Store) Video(ctx context.Context, id int64) (domain.Video, error) {
	return scanVideo(s.db.QueryRowContext(ctx, "SELECT "+videoFields+" FROM videos v WHERE v.id=? AND v.status='published'", id))
}
func (s *Store) Videos(ctx context.Context, ids []int64) ([]domain.Video, error) {
	result := make([]domain.Video, 0, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+videoFields+" FROM videos v WHERE v.status='published' AND v.id IN ("+placeholders(len(ids))+")", idArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanVideo(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
func videoQuery(q domain.VideoQuery) (string, []any, error) {
	if !validPage(q.Before, q.Limit) || q.AuthorID < 0 || q.ViewerID < 0 {
		return "", nil, domain.ErrInvalid
	}
	query := "SELECT " + videoFields + " FROM videos v WHERE v.status='published'"
	args := make([]any, 0, 8)
	if q.Favorites {
		if q.ViewerID <= 0 {
			return "", nil, domain.ErrInvalid
		}
		// A pending intent overrides the materialized row, including removals.
		query = "SELECT " + videoFields + " FROM videos v JOIN (" + `
			SELECT r.video_id FROM reactions r
			WHERE r.user_id=? AND r.kind='favorite' AND r.active=TRUE AND NOT EXISTS (
			 SELECT 1 FROM reaction_intents i JOIN reaction_commands c ON c.id=i.command_id
			 WHERE i.user_id=r.user_id AND i.video_id=r.video_id AND i.kind=r.kind AND c.status='pending')
			UNION ALL
			SELECT i.video_id FROM reaction_intents i JOIN reaction_commands c ON c.id=i.command_id
			WHERE i.user_id=? AND i.kind='favorite' AND i.active=TRUE AND c.status='pending'
		) fav ON fav.video_id=v.id WHERE v.status='published'`
		args = append(args, q.ViewerID, q.ViewerID)
	}
	if q.AuthorID > 0 {
		query += " AND v.author_id=?"
		args = append(args, q.AuthorID)
	}
	if q.AuthorIDs != nil {
		if len(q.AuthorIDs) == 0 {
			query += " AND 1=0"
		} else {
			query += " AND v.author_id IN (" + placeholders(len(q.AuthorIDs)) + ")"
			args = append(args, idArgs(q.AuthorIDs)...)
		}
	}
	if q.Before.Time > 0 {
		query += " AND (v.published_at < ? OR (v.published_at = ? AND v.id < ?))"
		args = append(args, q.Before.Time, q.Before.Time, q.Before.ID)
	}
	query += " ORDER BY v.published_at DESC, v.id DESC LIMIT ?"
	args = append(args, q.Limit)
	return query, args, nil
}
func (s *Store) ListVideos(ctx context.Context, q domain.VideoQuery) ([]domain.Video, error) {
	query, args, err := videoQuery(q)
	if err != nil {
		return nil, err
	}
	return s.queryVideos(ctx, q.Limit, query, args...)
}
func (s *Store) queryVideos(ctx context.Context, limit int, query string, args ...any) ([]domain.Video, error) {
	result := make([]domain.Video, 0, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanVideo(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
func lockVideo(ctx context.Context, tx *sql.Tx, id int64) (domain.Video, error) {
	return scanVideo(tx.QueryRowContext(ctx, "SELECT "+videoFields+" FROM videos v WHERE v.id=? FOR UPDATE", id))
}
func readLockVideo(ctx context.Context, tx *sql.Tx, id int64) (domain.Video, error) {
	return scanVideo(tx.QueryRowContext(ctx, "SELECT "+videoFields+" FROM videos v WHERE v.id=? FOR SHARE", id))
}
func (s *Store) DeleteVideo(ctx context.Context, id, actor int64) error {
	return s.transact(ctx, func(tx *sql.Tx) error {
		v, err := lockVideo(ctx, tx, id)
		if err != nil {
			return err
		}
		if v.AuthorID != actor {
			return domain.ErrForbidden
		}
		if v.Status == "deleted" {
			return nil
		}
		now := domain.NowMS()
		if _, err = tx.ExecContext(ctx, `UPDATE videos SET status='deleted',deleted_at=? WHERE id=?`, now, id); err != nil {
			return err
		}
		// Visibility is part of hot projection membership. A version gap forces
		// a consistent rebuild which removes deleted rows before the rank cap.
		if _, err = tx.ExecContext(ctx, `UPDATE heat_projection SET version=version+1 WHERE singleton=1`); err != nil {
			return err
		}
		events, err := mutationEvents("video.deleted", domain.EventData{VideoID: id, AuthorID: v.AuthorID, ActorID: actor, PublishedAt: v.PublishedAt}, now, false)
		if err != nil {
			return err
		}
		return enqueue(ctx, tx, events)
	})
}

func (s *Store) AppendInbox(ctx context.Context, items []domain.InboxItem) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) > 1000 {
		return domain.ErrInvalid
	}
	entries := make([][2]int64, 0, len(items))
	for _, item := range items {
		if item.UserID <= 0 || item.VideoID <= 0 {
			return domain.ErrInvalid
		}
		entries = append(entries, [2]int64{item.UserID, item.VideoID})
	}
	input, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	// One atomic statement. A replay never overwrites authoritative metadata;
	// a constraint error other than a duplicate key is still fatal.
	_, err = s.db.ExecContext(ctx, `INSERT INTO feed_inbox (user_id,video_id,author_id,published_at)
		SELECT wanted.user_id,v.id,v.author_id,v.published_at
		FROM JSON_TABLE(?, '$[*]' COLUMNS (user_id BIGINT PATH '$[0]', vid BIGINT PATH '$[1]')) AS wanted
		JOIN videos v ON v.id=wanted.vid AND v.status='published'
		ORDER BY wanted.user_id,v.id
		ON DUPLICATE KEY UPDATE video_id=feed_inbox.video_id`, string(input))
	return mapError(err)
}
func (s *Store) Inbox(ctx context.Context, user int64, before domain.Cursor, limit int) ([]domain.Video, error) {
	if user <= 0 || !validPage(before, limit) {
		return nil, domain.ErrInvalid
	}
	query := "SELECT " + videoFields + " FROM feed_inbox i JOIN videos v ON v.id=i.video_id JOIN follows f ON f.follower_id=i.user_id AND f.author_id=v.author_id AND f.active=TRUE WHERE i.user_id=? AND v.status='published'"
	args := []any{user}
	if before.Time > 0 {
		query += " AND (i.published_at < ? OR (i.published_at = ? AND i.video_id < ?))"
		args = append(args, before.Time, before.Time, before.ID)
	}
	query += " ORDER BY i.published_at DESC,i.video_id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]domain.Video, 0, limit)
	for rows.Next() {
		v, err := scanVideo(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
