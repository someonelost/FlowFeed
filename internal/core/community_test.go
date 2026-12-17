package core

import (
	"context"
	"errors"
	"testing"

	"strata/internal/domain"
)

type communityStub struct {
	domain.Repository
	profile domain.UserProfile
	items   []domain.UserConnection
	missing bool
	after   int64
	limit   int
	viewer  int64
}

func (r *communityStub) User(context.Context, int64) (domain.User, error) {
	if r.missing {
		return domain.User{}, domain.ErrNotFound
	}
	return domain.User{ID: 2, PasswordHash: "private"}, nil
}
func (r *communityStub) PublicProfile(_ context.Context, target, viewer int64) (domain.UserProfile, error) {
	r.viewer = viewer
	return r.profile, nil
}
func (r *communityStub) UserConnections(_ context.Context, target, viewer int64, kind string, after int64, n int) ([]domain.UserConnection, error) {
	r.after, r.limit, r.viewer = after, n, viewer
	return r.items, nil
}

func TestCommunityProfileRedactsCredentials(t *testing.T) {
	r := &communityStub{profile: domain.UserProfile{User: domain.User{ID: 2, PasswordHash: "secret"}, FollowerCount: 3, IsFollowing: true}}
	p, err := testService(r).PublicProfile(context.Background(), 2, 9)
	if err != nil || p.User.PasswordHash != "" || !p.IsFollowing || p.FollowerCount != 3 || r.viewer != 9 {
		t.Fatalf("public profile=%+v viewer=%d err=%v", p, r.viewer, err)
	}
}

func TestCommunityConnectionsPaginationAndRedaction(t *testing.T) {
	r := &communityStub{items: []domain.UserConnection{{User: domain.User{ID: 5, PasswordHash: "private"}}, {User: domain.User{ID: 6}}, {User: domain.User{ID: 9}}}}
	p, err := testService(r).Connections(context.Background(), 2, 7, "following", "4", 2)
	if err != nil || len(p.Items) != 2 || !p.HasMore || p.NextCursor != "6" || p.Items[0].User.PasswordHash != "" || r.after != 4 || r.limit != 3 || r.viewer != 7 {
		t.Fatalf("page=%+v repo=%+v err=%v", p, r, err)
	}
	r.items = nil
	p, err = testService(r).Connections(context.Background(), 2, 0, "followers", "", 2)
	if err != nil || p.Items == nil || p.HasMore || p.NextCursor != "" {
		t.Fatalf("empty page=%+v err=%v", p, err)
	}
	r.missing = true
	if _, err = testService(r).Connections(context.Background(), 404, 0, "followers", "", 2); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing target err=%v", err)
	}
}

func TestCommunityRejectsInvalidParametersBeforePersistence(t *testing.T) {
	s := testService(&stubRepo{})
	for _, cursor := range []string{"0", "-1", "01", "+1", " 1", "9223372036854775808", "a"} {
		if _, err := s.Connections(context.Background(), 2, 0, "followers", cursor, 12); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("cursor=%q err=%v", cursor, err)
		}
	}
	for _, c := range []struct {
		target, viewer int64
		kind           string
		limit          int
	}{{0, 0, "followers", 12}, {2, -1, "followers", 12}, {2, 0, "friends", 12}, {2, 0, "followers", 0}, {2, 0, "followers", 51}} {
		if _, err := s.Connections(context.Background(), c.target, c.viewer, c.kind, "", c.limit); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("case=%+v err=%v", c, err)
		}
	}
}

func (r *communityStub) FollowerCount(context.Context, int64) (int64, error) {
	return r.profile.FollowerCount, nil
}

func TestUserSummary(t *testing.T) {
	r := &communityStub{profile: domain.UserProfile{FollowerCount: 3}}
	s := testService(r)
	user, count, err := s.UserSummary(t.Context(), 2)
	if err != nil || count != 3 || user.ID != 2 || user.PasswordHash != "" {
		t.Fatalf("summary: %+v %d %v", user, count, err)
	}
	r.missing = true
	if _, _, err = s.UserSummary(t.Context(), 2); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
}
