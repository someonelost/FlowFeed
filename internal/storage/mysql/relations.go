package mysql

import (
	"context"
	"database/sql"
	"flowfeed/internal/domain"
)

func (s *Store) SetFollow(ctx context.Context, actor, target int64, active bool) (bool, error) {
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockUsers(ctx, tx, actor, target); err != nil {
			return err
		}
		// Materialize a tombstone first. Concurrent state transitions lock the same
		// existing key even if this is the first follow/unfollow request.
		_, err := tx.ExecContext(ctx, `INSERT INTO follows (follower_id,author_id,active,updated_at) VALUES (?,?,FALSE,?) ON DUPLICATE KEY UPDATE follower_id=follower_id`, actor, target, domain.NowMS())
		if err != nil {
			return err
		}
		var current bool
		if err = tx.QueryRowContext(ctx, `SELECT active FROM follows WHERE follower_id=? AND author_id=? FOR UPDATE`, actor, target).Scan(&current); err != nil {
			return err
		}
		if current == active {
			return nil
		}
		now := domain.NowMS()
		if _, err = tx.ExecContext(ctx, `UPDATE follows SET active=?,updated_at=? WHERE follower_id=? AND author_id=?`, active, now, actor, target); err != nil {
			return err
		}
		events, err := mutationEvents("follow.changed", domain.EventData{ActorID: actor, TargetID: target, AuthorID: target, Active: active}, now, false)
		if err != nil {
			return err
		}
		if err = enqueue(ctx, tx, events); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}
func (s *Store) FollowingIDs(ctx context.Context, user int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT author_id FROM follows WHERE follower_id=? AND active=TRUE ORDER BY author_id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}
func (s *Store) Followers(ctx context.Context, author, after int64, limit int) ([]int64, error) {
	if author <= 0 || after < 0 || limit <= 0 || limit > 1000 {
		return nil, domain.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT follower_id FROM follows WHERE author_id=? AND active=TRUE AND follower_id>? ORDER BY follower_id LIMIT ?`, author, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}
func (s *Store) FollowerCount(ctx context.Context, author int64) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM follows WHERE author_id=? AND active=TRUE`, author).Scan(&n)
	return n, err
}

// SetReaction is the original synchronous test baseline. Production HTTP writes
// use AcceptReaction; only ApplyReactionCommand materializes accepted intents.
func (s *Store) SetReaction(ctx context.Context, kind string, actor, videoID int64, active bool) (bool, error) {
	if (kind != "like" && kind != "favorite") || actor <= 0 || videoID <= 0 {
		return false, domain.ErrInvalid
	}
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		v, err := readLockVideo(ctx, tx, videoID)
		if err != nil {
			return err
		}
		if v.Status != "published" {
			return domain.ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO reactions (user_id,video_id,kind,active,updated_at) VALUES (?,?,?,FALSE,?) ON DUPLICATE KEY UPDATE user_id=user_id`, actor, videoID, kind, domain.NowMS())
		if err != nil {
			return err
		}
		var current bool
		if err = tx.QueryRowContext(ctx, `SELECT active FROM reactions WHERE user_id=? AND video_id=? AND kind=? FOR UPDATE`, actor, videoID, kind).Scan(&current); err != nil {
			return err
		}
		if current == active {
			return nil
		}
		now := domain.NowMS()
		if _, err = tx.ExecContext(ctx, `UPDATE reactions SET active=?,updated_at=? WHERE user_id=? AND video_id=? AND kind=?`, active, now, actor, videoID, kind); err != nil {
			return err
		}
		delta := int64(-1)
		if active {
			delta = 1
		}
		data := domain.EventData{VideoID: videoID, AuthorID: v.AuthorID, ActorID: actor, Kind: kind, Active: active, Delta: delta, PublishedAt: v.PublishedAt}
		events, err := mutationEvents("reaction.changed", data, now, true)
		if err != nil {
			return err
		}
		if err = enqueue(ctx, tx, events); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}
func (s *Store) Reactions(ctx context.Context, user int64, ids []int64) (map[int64]domain.Reaction, error) {
	result := make(map[int64]domain.Reaction, len(ids))
	if len(ids) == 0 || user <= 0 {
		return result, nil
	}
	in := placeholders(len(ids))
	batch := append([]any{user}, idArgs(ids)...)
	args := append(append(batch, batch...), batch...)
	// One MVCC statement prevents a worker commit between fact and intent reads
	// from briefly hiding the caller's own accepted state. A follow can exist
	// even when the viewer has never reacted to this particular video.
	rows, err := s.db.QueryContext(ctx, `
		SELECT video_id,kind,active,0 AS priority FROM reactions
		WHERE user_id=? AND video_id IN (`+in+`)
		UNION ALL
		SELECT i.video_id,i.kind,i.active,1 FROM reaction_intents i
		JOIN reaction_commands c ON c.id=i.command_id AND c.status='pending'
		WHERE i.user_id=? AND i.video_id IN (`+in+`)
		UNION ALL
		SELECT v.id,'follow',f.active,0 FROM videos v
		JOIN follows f ON f.author_id=v.author_id AND f.active=TRUE
		WHERE f.follower_id=? AND v.id IN (`+in+`) AND f.follower_id<>v.author_id
		ORDER BY priority`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var kind string
		var active bool
		var priority int
		if err = rows.Scan(&id, &kind, &active, &priority); err != nil {
			return nil, err
		}
		r := result[id]
		switch kind {
		case "like":
			r.Liked = active
		case "favorite":
			r.Favorited = active
		case "follow":
			r.Following = active
		}
		result[id] = r
	}
	return result, rows.Err()
}
func (s *Store) Counts(ctx context.Context, ids []int64) (map[int64]domain.Counts, error) {
	result := make(map[int64]domain.Counts, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT video_id,GREATEST(likes,0),GREATEST(favorites,0),GREATEST(comments,0),GREATEST(views,0) FROM video_counts WHERE video_id IN (`+placeholders(len(ids))+`)`, idArgs(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var c domain.Counts
		if err = rows.Scan(&id, &c.Likes, &c.Favorites, &c.Comments, &c.Views); err != nil {
			return nil, err
		}
		result[id] = c
	}
	return result, rows.Err()
}
