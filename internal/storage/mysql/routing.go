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
