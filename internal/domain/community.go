package domain

import "context"

// UserProfile contains public information only. Password hashes and recovery
// channels are never part of the community read model.
type UserProfile struct {
	User           User  `json:"user"`
	PublishedCount int64 `json:"published_count"`
	FollowingCount int64 `json:"following_count"`
	FollowerCount  int64 `json:"follower_count"`
	IsFollowing    bool  `json:"is_following"`
}

type UserConnection struct {
	User        User `json:"user"`
	IsFollowing bool `json:"is_following"`
}

type ConnectionPage struct {
	Items      []UserConnection `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more"`
}

// CommunityRepository extends the persistence contract without forcing feed
// workers to implement HTTP-specific public profile queries.
type CommunityRepository interface {
	PublicProfile(context.Context, int64, int64) (UserProfile, error)
	UserConnections(context.Context, int64, int64, string, int64, int) ([]UserConnection, error)
}
