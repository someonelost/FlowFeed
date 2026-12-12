package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"flowfeed/internal/domain"
)

func (s *Service) mediaBudgetRepository() (domain.MediaBudgetRepository, error) {
	r, ok := s.repo.(domain.MediaBudgetRepository)
	if !ok {
		return nil, domain.ErrUploadUnavailable
	}
	return r, nil
}

func (s *Service) CheckMediaAdmission(ctx context.Context, owner, minimum int64) error {
	if err := checkActor(owner); err != nil {
		return err
	}
	if minimum <= 0 {
		return domain.ErrInvalid
	}
	r, err := s.mediaBudgetRepository()
	if err != nil {
		return err
	}
	return r.CheckMediaAdmission(ctx, owner, minimum)
}
func (s *Service) AdoptMedia(ctx context.Context, owner int64, path string, size int64) error {
	if err := checkActor(owner); err != nil {
		return err
	}
	if !validMediaPath(owner, path, false) && !validMediaPath(owner, path, true) || size <= 0 {
		return invalid("media path")
	}
	r, err := s.mediaBudgetRepository()
	if err != nil {
		return err
	}
	return r.AdoptMedia(ctx, domain.MediaAsset{Path: path, UserID: owner, Size: size, CreatedAt: s.now().UnixMilli()}, false)
}
func (s *Service) ReleaseMedia(ctx context.Context, owner int64, path string, files domain.MediaFiles) error {
	if err := checkActor(owner); err != nil {
		return err
	}
	if files == nil || !validMediaPath(owner, path, false) && !validMediaPath(owner, path, true) {
		return invalid("media path")
	}
	r, err := s.mediaBudgetRepository()
	if err != nil {
		return err
	}
	return r.ReleaseMedia(ctx, owner, path, func() error { return files.RemoveMedia(owner, path) })
}
func (s *Service) CleanupUnpublishedMedia(ctx context.Context, files domain.MediaFiles, limit int) (int, error) {
	if files == nil {
		return 0, domain.ErrUploadUnavailable
	}
	r, err := s.mediaBudgetRepository()
	if err != nil {
		return 0, err
	}
	now := s.now()
	before := now.Add(-24 * time.Hour).UnixMilli()
	items, err := r.ExpiredMedia(ctx, before, now.UnixMilli(), limit)
	if err != nil {
		return 0, err
	}
	count := 0
	var failures error
	for _, asset := range items {
		if ctx.Err() != nil {
			return count, errors.Join(failures, ctx.Err())
		}
		step, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = r.CollectMedia(step, asset.UserID, asset.Path, before, func() error { return files.RemoveMedia(asset.UserID, asset.Path) })
		cancel()
		if errors.Is(err, domain.ErrConflict) {
			continue
		}
		if err != nil {
			s.cleanupFailed("asset")
			retryErr := r.DeferMediaCleanup(ctx, asset.Path, asset.CreatedAt, now.Add(cleanupBackoff).UnixMilli())
			failures = errors.Join(failures, fmt.Errorf("asset %s: %w", asset.Path, err), retryErr)
			continue
		}
		count++
	}
	return count, failures
}
