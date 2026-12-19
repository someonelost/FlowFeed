package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"strata/internal/domain"
)

func validUploadID(id string) bool { return len(id) == 32 && validUploadHex(id) }
func validUploadHex(value string) bool {
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return value != ""
}

func uploadExpired(u domain.Upload, now int64) bool {
	return u.Status == "expired" || u.Status == "expiring" || u.Status == "receiving" && u.ExpiresAt <= now
}
func (s *Service) uploadRepository() (domain.UploadRepository, error) {
	r, ok := s.repo.(domain.UploadRepository)
	if !ok {
		return nil, domain.ErrUploadUnavailable
	}
	return r, nil
}

func (s *Service) CreateUpload(ctx context.Context, actor int64, in domain.UploadInput, files domain.UploadFiles) (domain.Upload, error) {
	if err := checkActor(actor); err != nil {
		return domain.Upload{}, err
	}
	if files == nil {
		return domain.Upload{}, domain.ErrUploadUnavailable
	}
	in.Filename = strings.TrimSpace(in.Filename)
	if !validText(in.Filename, 1, 180, false) || strings.ContainsAny(in.Filename, "/\\") || len(in.SHA256) != 64 || !validUploadHex(in.SHA256) {
		return domain.Upload{}, invalid("upload metadata")
	}
	maximum := int64(128 << 20)
	if in.Kind == "cover" {
		maximum = 5 << 20
		if in.MIME != "image/jpeg" && in.MIME != "image/png" && in.MIME != "image/webp" {
			return domain.Upload{}, invalid("upload mime")
		}
	} else if in.Kind != "video" || in.MIME != "video/mp4" && in.MIME != "video/webm" {
		return domain.Upload{}, invalid("upload mime")
	}
	if in.Size <= 0 || in.Size > maximum {
		return domain.Upload{}, invalid("upload size")
	}
	r, err := s.uploadRepository()
	if err != nil {
		return domain.Upload{}, err
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return domain.Upload{}, err
	}
	now := s.now().UTC()
	u := domain.Upload{ID: hex.EncodeToString(random[:]), UserID: actor, Filename: in.Filename, Kind: in.Kind, MIME: in.MIME, Size: in.Size, SHA256: in.SHA256, ChunkSize: domain.UploadChunkSize, PartCount: int((in.Size + domain.UploadChunkSize - 1) / domain.UploadChunkSize), Status: "receiving", CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(24 * time.Hour).UnixMilli(), Parts: []domain.UploadPart{}}
	return r.CreateUpload(ctx, u, func(previous domain.Upload) bool { return files.Exists(previous.UserID, previous.MediaPath) })
}

func (s *Service) Upload(ctx context.Context, actor int64, id string) (domain.Upload, error) {
	if err := checkActor(actor); err != nil {
		return domain.Upload{}, err
	}
	if !validUploadID(id) {
		return domain.Upload{}, invalid("upload id")
	}
	r, err := s.uploadRepository()
	if err != nil {
		return domain.Upload{}, err
	}
	u, err := r.Upload(ctx, actor, id)
	if err == nil && uploadExpired(u, s.now().UnixMilli()) {
		err = domain.ErrUploadExpired
	}
	return u, err
}

func (s *Service) Uploads(ctx context.Context, actor int64) ([]domain.Upload, error) {
	if err := checkActor(actor); err != nil {
		return nil, err
	}
	r, err := s.uploadRepository()
	if err != nil {
		return nil, err
	}
	return r.Uploads(ctx, actor, s.now().UnixMilli())
}

func (s *Service) PutUploadPart(ctx context.Context, actor int64, id string, number int, digest string, body io.Reader, files domain.UploadFiles) (domain.UploadPart, error) {
	if err := checkActor(actor); err != nil {
		return domain.UploadPart{}, err
	}
	if !validUploadID(id) || number < 0 || len(digest) != 64 || !validUploadHex(digest) || files == nil {
		return domain.UploadPart{}, invalid("upload part")
	}
	r, err := s.uploadRepository()
	if err != nil {
		return domain.UploadPart{}, err
	}
	var part domain.UploadPart
	_, err = r.MutateUpload(ctx, actor, id, func(u *domain.Upload) error {
		if uploadExpired(*u, s.now().UnixMilli()) {
			return domain.ErrUploadExpired
		}
		if u.Status != "receiving" {
			return domain.ErrConflict
		}
		if number >= u.PartCount {
			return invalid("upload part")
		}
		existing := false
		for _, p := range u.Parts {
			if p.Number == number {
				if p.SHA256 != digest {
					return domain.ErrConflict
				}
				existing = true
				break
			}
		}
		// The rename may have succeeded while the SQL receipt is pending.
		// A late retry must not recreate the private directory after merge.
		if existing && len(u.Parts) == u.PartCount {
			path, err := files.UploadResultPath(*u)
			if err != nil {
				return err
			}
			if files.Exists(actor, path) {
				return domain.ErrConflict
			}
		}
		var err error
		part, err = files.WriteUploadPart(ctx, *u, number, digest, body)
		if err != nil {
			return err
		}
		if !existing {
			u.Parts = append(u.Parts, part)
		}
		return nil
	})
	return part, err
}

func (s *Service) CompleteUpload(ctx context.Context, actor int64, id string, files domain.UploadFiles) (domain.Upload, error) {
	if err := checkActor(actor); err != nil {
		return domain.Upload{}, err
	}
	if !validUploadID(id) || files == nil {
		return domain.Upload{}, invalid("upload id")
	}
	r, err := s.uploadRepository()
	if err != nil {
		return domain.Upload{}, err
	}
	// Heavy file work is serialized by the session row, not the global budget.
	// The receiving state still owns the reservation until the second commit.
	var path string
	prepared, err := r.MutateUpload(ctx, actor, id, func(u *domain.Upload) error {
		if uploadExpired(*u, s.now().UnixMilli()) {
			return domain.ErrUploadExpired
		}
		if u.Status == "completed" {
			if !files.Exists(u.UserID, u.MediaPath) {
				return domain.ErrNotFound
			}
			return nil
		}
		if u.Status != "receiving" {
			return domain.ErrConflict
		}
		if len(u.Parts) != u.PartCount {
			return invalid("upload incomplete")
		}
		var err error
		path, err = files.CompleteUpload(ctx, *u)
		return err
	})
	if err != nil || prepared.Status == "completed" {
		return prepared, err
	}
	return r.MutateUploadBudget(ctx, actor, id, func(u *domain.Upload) error {
		if uploadExpired(*u, s.now().UnixMilli()) {
			return domain.ErrUploadExpired
		}
		if u.Status != "receiving" && (u.Status != "completed" || u.MediaPath != path) {
			return domain.ErrConflict
		}
		if !files.Exists(u.UserID, path) {
			return domain.ErrNotFound
		}
		u.Status, u.MediaPath = "completed", path
		return nil
	})
}

func (s *Service) CancelUpload(ctx context.Context, actor int64, id string, expectedCreatedAt int64, files domain.UploadFiles) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if !validUploadID(id) || files == nil {
		return invalid("upload id")
	}
	r, err := s.uploadRepository()
	if err != nil {
		return err
	}
	u, err := r.MutateUpload(ctx, actor, id, func(u *domain.Upload) error {
		if u.Status == "completed" || (expectedCreatedAt != 0 && expectedCreatedAt != u.CreatedAt) {
			return domain.ErrConflict
		}
		if u.Status != "cancelled" && u.Status != "expired" {
			u.Status = "cancelling"
			u.ExpiresAt = min(u.ExpiresAt, s.now().UnixMilli())
		}
		return nil
	})
	if err != nil {
		return err
	}
	if u.Status != "cancelling" {
		return nil
	}
	_, err = r.FinishUploadCleanup(ctx, actor, id, files)
	return err
}

// CleanupExpiredUploads is called by the API lifecycle loop, not by a request
// with an arbitrary user ID. Only abnormally unfinished public results may
// be removed, under the same budget lock as publication and asset collection.
func (s *Service) CleanupExpiredUploads(ctx context.Context, files domain.UploadFiles, limit int) (int, error) {
	if files == nil {
		return 0, domain.ErrUploadUnavailable
	}
	r, err := s.uploadRepository()
	if err != nil {
		return 0, err
	}
	now := s.now().UnixMilli()
	items, err := r.ExpiredUploads(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	count := 0
	var failures error
	for _, item := range items {
		if ctx.Err() != nil {
			return count, errors.Join(failures, ctx.Err())
		}
		changed, err := cleanupUpload(ctx, r, files, item, now)
		if err != nil {
			s.cleanupFailed("upload")
			retryErr := r.DeferUploadCleanup(ctx, item.ID, now, now+cleanupBackoff.Milliseconds())
			failures = errors.Join(failures, fmt.Errorf("upload %s: %w", item.ID, err), retryErr)
		} else if changed {
			count++
		}
	}
	return count, failures
}

const cleanupBackoff = 30 * time.Minute

func cleanupUpload(ctx context.Context, r domain.UploadRepository, files domain.UploadFiles, item domain.Upload, now int64) (bool, error) {
	step, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	u, err := r.MutateUpload(step, item.UserID, item.ID, func(u *domain.Upload) error {
		if u.Status == "receiving" && u.ExpiresAt <= now {
			u.Status = "expiring"
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if u.Status != "expiring" && u.Status != "cancelling" {
		return false, nil
	}
	return r.FinishUploadCleanup(step, item.UserID, item.ID, files)
}
