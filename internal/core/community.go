package core

import (
	"context"
	"strconv"

	"strata/internal/domain"
)

func (s *Service) PublicProfile(ctx context.Context, target, viewer int64) (domain.UserProfile, error) {
	if target < 1 || viewer < 0 {
		return domain.UserProfile{}, domain.ErrInvalid
	}
	profile, err := s.repo.PublicProfile(ctx, target, viewer)
	profile.User = publicUser(profile.User)
	return profile, err
}

func (s *Service) Connections(ctx context.Context, target, viewer int64, kind, cursor string, limit int) (domain.ConnectionPage, error) {
	page := domain.ConnectionPage{Items: []domain.UserConnection{}}
	if target < 1 || viewer < 0 || (kind != "following" && kind != "followers") || limit < 1 || limit > 50 {
		return page, domain.ErrInvalid
	}
	var after int64
	if cursor != "" {
		var err error
		after, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || after < 1 || strconv.FormatInt(after, 10) != cursor {
			return page, invalid("connection cursor")
		}
	}
	// An empty relation page must not make a missing account look like an
	// existing account with zero followers.
	if _, err := s.repo.User(ctx, target); err != nil {
		return page, err
	}
	items, err := s.repo.UserConnections(ctx, target, viewer, kind, after, limit+1)
	if err != nil {
		return page, err
	}
	if len(items) > limit {
		page.HasMore = true
		items = items[:limit]
		page.NextCursor = strconv.FormatInt(items[len(items)-1].User.ID, 10)
	}
	for i := range items {
		items[i].User = publicUser(items[i].User)
	}
	if items != nil {
		page.Items = items
	}
	return page, nil
}

// UserSummary serves the compact profile used by the original user endpoint.
func (s *Service) UserSummary(ctx context.Context, id int64) (domain.User, int64, error) {
	if id <= 0 {
		return domain.User{}, 0, domain.ErrInvalid
	}
	user, err := s.repo.User(ctx, id)
	if err != nil {
		return domain.User{}, 0, err
	}
	followers, err := s.repo.FollowerCount(ctx, id)
	if err != nil {
		return domain.User{}, 0, err
	}
	return publicUser(user), followers, nil
}
