package mysql

import (
	"context"

	"flowfeed/internal/domain"
)

// MarkPullAuthor is sticky: an author whose historical posts were not fanned
// out must remain readable through the pull path even after follower demotion.
func (s *Store) MarkPullAuthor(ctx context.Context, author int64) error {
	if author <= 0 {
		return domain.ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO author_delivery (author_id,pull_mode) VALUES (?,TRUE) ON DUPLICATE KEY UPDATE pull_mode=TRUE`, author)
	return mapError(err)
}

// PullAuthorIDs classifies all followed authors in a single bound query. Active
// follower counting uses ix_follows_fanout rather than an RPC/query per author.
// Only explicitly supplied authors are returned, in deterministic order.
func (s *Store) PullAuthorIDs(ctx context.Context, followed []int64, threshold int64) ([]int64, error) {
	result := make([]int64, 0)
	if threshold <= 0 {
		return nil, domain.ErrInvalid
	}
	if len(followed) == 0 {
		return result, nil
	}
	for _, id := range followed {
		if id <= 0 {
			return nil, domain.ErrInvalid
		}
	}
	query := `SELECT u.id FROM users u LEFT JOIN author_delivery d ON d.author_id=u.id WHERE u.id IN (` + placeholders(len(followed)) + `) AND (d.pull_mode=TRUE OR (SELECT COUNT(*) FROM follows f WHERE f.author_id=u.id AND f.active=TRUE)>=?) ORDER BY u.id`
	args := idArgs(followed)
	args = append(args, threshold)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}

func (s *Store) Follows(ctx context.Context, viewer, author int64) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM follows WHERE follower_id=? AND author_id=? AND active=TRUE)", viewer, author).Scan(&active)
	return active, err
}

// Stop after the threshold-th active follower instead of counting the whole fan base.
const pullPredicate = `(d.pull_mode IS TRUE OR
 (SELECT f.follower_id FROM follows f WHERE f.author_id=a.author_id AND f.active=TRUE LIMIT ?,1) IS NOT NULL)`

func (s *Store) ShouldPull(ctx context.Context, author, threshold int64) (bool, error) {
	if author <= 0 || threshold < 1 {
		return false, domain.ErrInvalid
	}
	var pull bool
	err := s.db.QueryRowContext(ctx, "SELECT "+pullPredicate+" FROM (SELECT ? AS author_id) a LEFT JOIN author_delivery d ON d.author_id=a.author_id", threshold-1, author).Scan(&pull)
	return pull, err
}

func (s *Store) FollowingPage(ctx context.Context, viewer int64, before domain.Cursor, limit int) ([]domain.Video, error) {
	if viewer <= 0 || !validPage(before, limit) {
		return nil, domain.ErrInvalid
	}
	// Start with the ordered inbox index instead of expanding every followed author's videos.
	// Only committed promotions can bypass fanout, even during threshold changes.
	// Limit each ordered branch before deduplicating sticky authors present in both.
	inbox := `SELECT i.video_id AS id,i.published_at FROM feed_inbox i
 STRAIGHT_JOIN follows a ON a.follower_id=i.user_id AND a.author_id=i.author_id AND a.active=TRUE
 STRAIGHT_JOIN videos v ON v.id=i.video_id AND v.status='published' AND v.author_id=i.author_id
 WHERE i.user_id=? AND a.author_id<>i.user_id`
	pull := `SELECT v.id,v.published_at FROM follows a
 JOIN author_delivery d ON d.author_id=a.author_id
 JOIN videos v ON v.author_id=a.author_id AND v.status='published'
 WHERE a.follower_id=? AND a.active=TRUE AND a.author_id<>a.follower_id AND d.pull_mode=TRUE`
	args := []any{viewer}
	if before.Time > 0 {
		inbox += " AND (i.published_at<? OR (i.published_at=? AND i.video_id<?))"
		pull += " AND (v.published_at<? OR (v.published_at=? AND v.id<?))"
		args = append(args, before.Time, before.Time, before.ID)
	}
	args = append(args, limit, viewer)
	if before.Time > 0 {
		args = append(args, before.Time, before.Time, before.ID)
	}
	args = append(args, limit, limit)
	query := "SELECT " + videoFields + " FROM ((" + inbox + " ORDER BY i.published_at DESC,i.video_id DESC LIMIT ?) UNION DISTINCT (" + pull + " ORDER BY v.published_at DESC,v.id DESC LIMIT ?)) page JOIN videos v ON v.id=page.id ORDER BY page.published_at DESC,page.id DESC LIMIT ?"
	return s.queryVideos(ctx, limit, query, args...)
}
