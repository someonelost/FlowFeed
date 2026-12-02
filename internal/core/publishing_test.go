package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"flowfeed/internal/domain"
)

type publishingRepoStub struct {
	domain.Repository
	calls int
	video domain.Video
	key   string
}

func (r *publishingRepoStub) CreateVideoOnce(_ context.Context, video domain.Video, key string) (domain.Video, error) {
	r.calls++
	r.video, r.key = video, key
	video.ID = 42
	return video, nil
}

func TestPublicationOnceValidatesBeforePersistenceAndSharesCanonicalInput(t *testing.T) {
	r := &publishingRepoStub{}
	s := testService(r)
	input := domain.Video{ID: 99, AuthorID: 8, Title: "  我的作品  ", Description: "  说明  ", MediaPath: "/media/7/a.mp4", Status: "deleted"}
	if _, err := s.PublishVideoOnce(context.Background(), 0, input, "key"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("anonymous=%v", err)
	}
	for _, key := range []string{"", "bad key", strings.Repeat("x", 129)} {
		if _, err := s.PublishVideoOnce(context.Background(), 7, input, key); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("key=%q err=%v", key, err)
		}
	}
	wrongOwner := input
	wrongOwner.MediaPath = "/media/8/a.mp4"
	if _, err := s.PublishVideoOnce(context.Background(), 7, wrongOwner, "stable-key"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("cross-owner media=%v", err)
	}
	if r.calls != 0 {
		t.Fatal("invalid publication reached persistence")
	}
	result, err := s.PublishVideoOnce(context.Background(), 7, input, "stable-key")
	if err != nil || result.ID != 42 || r.key != "stable-key" || r.calls != 1 {
		t.Fatalf("result=%+v key=%q calls=%d err=%v", result, r.key, r.calls, err)
	}
	if r.video.AuthorID != 7 || r.video.ID != 0 || r.video.Status != "published" || r.video.Title != "我的作品" || r.video.Description != "说明" || r.video.PublishedAt != testNow.UnixMilli() {
		t.Fatalf("uncanonical publication=%+v", r.video)
	}
}
