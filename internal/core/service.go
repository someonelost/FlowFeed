// Package core owns business invariants independently of HTTP and persistence.
package core

import (
	"context"
	"fmt"
	"time"

	"flowfeed/internal/domain"
)

type Config struct {
	SessionTTL         time.Duration
	PasswordIterations int
	Now                func() time.Time
}

type Service struct {
	repo       domain.Repository
	now        func() time.Time
	ttl        time.Duration
	iterations int
}

func New(repo domain.Repository, cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 7 * 24 * time.Hour
	}
	if cfg.PasswordIterations < minPasswordIterations || cfg.PasswordIterations > maxPasswordIterations {
		cfg.PasswordIterations = defaultPasswordIterations
	}
	return &Service{repo: repo, now: cfg.Now, ttl: cfg.SessionTTL, iterations: cfg.PasswordIterations}
}

func invalid(field string) error { return fmt.Errorf("%w: %s", domain.ErrInvalid, field) }

func checkActor(actor int64) error {
	if actor <= 0 {
		return domain.ErrUnauthorized
	}
	return nil
}

func publicUser(u domain.User) domain.User {
	u.PasswordHash = ""
	return u
}

// publishedVideo never returns soft-deleted or unpublished content to social
// operations. The repository repeats this check within its write transaction.
func (s *Service) publishedVideo(ctx context.Context, id int64) (domain.Video, error) {
	if id <= 0 {
		return domain.Video{}, invalid("video_id")
	}
	v, err := s.repo.Video(ctx, id)
	if err != nil {
		return domain.Video{}, err
	}
	if v.Status != "published" {
		return domain.Video{}, domain.ErrNotFound
	}
	return v, nil
}
