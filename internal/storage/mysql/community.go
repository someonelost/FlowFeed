package mysql

import (
	"context"

	"flowfeed/internal/domain"
)

var _ domain.CommunityRepository = (*Store)(nil)

func (s *Store) PublicProfile(ctx context.Context, target, viewer int64) (domain.UserProfile, error) {
	if target < 1 || viewer < 0 {
		return domain.UserProfile{}, domain.ErrInvalid
	}
	var p domain.UserProfile
	err := s.db.QueryRowContext(ctx, `SELECT u.id,u.username,u.display_name,u.bio,u.role,u.created_at,
	 (SELECT COUNT(*) FROM videos WHERE author_id=u.id AND status='published'),
	 (SELECT COUNT(*) FROM follows WHERE follower_id=u.id AND active=TRUE),
	 (SELECT COUNT(*) FROM follows WHERE author_id=u.id AND active=TRUE),
	 EXISTS(SELECT 1 FROM follows WHERE follower_id=? AND author_id=u.id AND active=TRUE)
	 FROM users u WHERE u.id=?`, viewer, target).Scan(
		&p.User.ID, &p.User.Username, &p.User.DisplayName, &p.User.Bio, &p.User.Role, &p.User.CreatedAt,
		&p.PublishedCount, &p.FollowingCount, &p.FollowerCount, &p.IsFollowing,
	)
	return p, mapError(err)
}

func (s *Store) UserConnections(ctx context.Context, target, viewer int64, kind string, after int64, limit int) ([]domain.UserConnection, error) {
	if target < 1 || viewer < 0 || after < 0 || limit < 1 || limit > 51 || (kind != "following" && kind != "followers") {
		return nil, domain.ErrInvalid
	}
	// Both variants use the relation key directly and hydrate public users in a
	// single bounded statement. Column names are selected from constants only.
	owner, related := "follower_id", "author_id"
	if kind == "followers" {
		owner, related = "author_id", "follower_id"
	}
	query := `SELECT u.id,u.username,u.display_name,u.bio,u.role,u.created_at,
	 EXISTS(SELECT 1 FROM follows vf WHERE vf.follower_id=? AND vf.author_id=u.id AND vf.active=TRUE)
	 FROM follows f JOIN users u ON u.id=f.` + related +
		` WHERE f.` + owner + `=? AND f.active=TRUE AND f.` + related + `>?
	 ORDER BY f.` + related + ` ASC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, viewer, target, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.UserConnection, 0, limit)
	for rows.Next() {
		var item domain.UserConnection
		if err := rows.Scan(&item.User.ID, &item.User.Username, &item.User.DisplayName, &item.User.Bio, &item.User.Role, &item.User.CreatedAt, &item.IsFollowing); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
