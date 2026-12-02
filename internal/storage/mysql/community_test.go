package mysql

import (
	"context"
	"errors"
	"testing"

	"flowfeed/internal/domain"
)

func TestIntegrationCommunityProfileAndConnections(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, viewer, video := fixtureUsersVideo(t, s)
	third, err := s.CreateUser(ctx, domain.User{Username: "community_third", DisplayName: "第三位", PasswordHash: "never-public"})
	if err != nil {
		t.Fatal(err)
	}
	for _, relation := range [][2]int64{{viewer.ID, author.ID}, {viewer.ID, third.ID}, {third.ID, author.ID}, {author.ID, third.ID}} {
		if _, err = s.SetFollow(ctx, relation[0], relation[1], true); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.PublicProfile(ctx, author.ID, viewer.ID)
	if err != nil || p.PublishedCount != 1 || p.FollowerCount != 2 || p.FollowingCount != 1 || !p.IsFollowing || p.User.PasswordHash != "" {
		t.Fatalf("profile=%+v err=%v", p, err)
	}
	first, err := s.UserConnections(ctx, author.ID, viewer.ID, "followers", 0, 1)
	if err != nil || len(first) != 1 || first[0].User.ID != viewer.ID || first[0].IsFollowing || first[0].User.PasswordHash != "" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	next, err := s.UserConnections(ctx, author.ID, viewer.ID, "followers", first[0].User.ID, 1)
	if err != nil || len(next) != 1 || next[0].User.ID != third.ID || !next[0].IsFollowing {
		t.Fatalf("next=%+v err=%v", next, err)
	}
	if _, err = s.SetFollow(ctx, viewer.ID, third.ID, false); err != nil {
		t.Fatal(err)
	}
	rows, err := s.UserConnections(ctx, viewer.ID, author.ID, "following", 0, 10)
	if err != nil || len(rows) != 1 || rows[0].User.ID != author.ID {
		t.Fatalf("inactive relation included: %+v %v", rows, err)
	}
	if err = s.DeleteVideo(ctx, video.ID, author.ID); err != nil {
		t.Fatal(err)
	}
	p, err = s.PublicProfile(ctx, author.ID, 0)
	if err != nil || p.PublishedCount != 0 || p.IsFollowing {
		t.Fatalf("deleted work/guest=%+v err=%v", p, err)
	}
	if _, err = s.PublicProfile(ctx, 9223372036854775807, 0); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing=%v", err)
	}
	if _, err = s.UserConnections(ctx, author.ID, viewer.ID, "followers; DROP TABLE users", 0, 1); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("kind validation=%v", err)
	}
}
