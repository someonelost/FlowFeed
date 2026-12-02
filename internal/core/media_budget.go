package core

import (
	"context"
	"errors"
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
func (s *Service) ImportExistingMedia(ctx context.Context, files domain.MediaFiles) (int, error) {
	if files == nil {
		return 0, domain.ErrUploadUnavailable
	}
	r, err := s.mediaBudgetRepository()
	if err != nil {
		return 0, err
	}
	items, err := files.ExistingMedia()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, asset := range items {
		if err = ctx.Err(); err != nil {
			return count, err
		}
		if err = r.AdoptMedia(ctx, asset, true); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
func (s *Service) CleanupUnpublishedMedia(ctx context.Context, files domain.MediaFiles, limit int) (int, error) {
	if files == nil {
		return 0, domain.ErrUploadUnavailable
	}
	r, err := s.mediaBudgetRepository()
	if err != nil {
		return 0, err
	}
	before := s.now().Add(-24 * time.Hour).UnixMilli()
	items, err := r.ExpiredMedia(ctx, before, limit)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, asset := range items {
		err = r.CollectMedia(ctx, asset.UserID, asset.Path, before, func() error { return files.RemoveMedia(asset.UserID, asset.Path) })
		if errors.Is(err, domain.ErrConflict) {
			continue
		}
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
