package mysql

import (
	"context"
	"database/sql"
	"errors"
	"flowfeed/internal/domain"
	"fmt"
	"io/fs"
)

var _ domain.UploadRepository = (*Store)(nil)

const uploadFields = "id,user_id,filename,kind,mime,size,sha256,chunk_size,part_count,status,media_path,created_at,expires_at"

func scanUpload(row scanner) (domain.Upload, error) {
	var u domain.Upload
	err := row.Scan(&u.ID, &u.UserID, &u.Filename, &u.Kind, &u.MIME, &u.Size, &u.SHA256, &u.ChunkSize, &u.PartCount, &u.Status, &u.MediaPath, &u.CreatedAt, &u.ExpiresAt)
	u.Parts = []domain.UploadPart{}
	return u, mapError(err)
}

func uploadParts(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id string) ([]domain.UploadPart, error) {
	rows, err := q.QueryContext(ctx, `SELECT part_number,size,sha256 FROM upload_parts WHERE upload_id=? ORDER BY part_number`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.UploadPart{}
	for rows.Next() {
		var p domain.UploadPart
		if err := rows.Scan(&p.Number, &p.Size, &p.SHA256); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, rows.Err()
}

func uploadQuota(ctx context.Context, tx *sql.Tx, owner int64) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM upload_sessions WHERE user_id=? AND status IN ('receiving','cancelling','expiring')`, owner).Scan(&count); err != nil {
		return err
	}
	if count >= 3 {
		return domain.ErrUploadQuota
	}
	return nil
}

func (s *Store) CreateUpload(ctx context.Context, u domain.Upload, available func(domain.Upload) bool) (domain.Upload, error) {
	if available == nil {
		return domain.Upload{}, domain.ErrUploadUnavailable
	}
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		// Serialize admission; retries of the same file reuse a live
		// session, so reconnects do not exhaust the in-flight quota.
		existing, err := scanUpload(tx.QueryRowContext(ctx, "SELECT "+uploadFields+` FROM upload_sessions WHERE user_id=? AND sha256=? AND kind=? AND size=? AND mime=? AND (status='completed' OR (status='receiving' AND expires_at>?)) ORDER BY (status='completed') DESC,created_at DESC LIMIT 1 FOR UPDATE`, u.UserID, u.SHA256, u.Kind, u.Size, u.MIME, u.CreatedAt))
		if err == nil {
			if existing.Status == "completed" && !available(existing) {
				if err := uploadQuota(ctx, tx, u.UserID); err != nil {
					return err
				}
				active, err := activeMedia(ctx, tx, u.UserID, existing.MediaPath)
				if err != nil {
					return err
				}
				if !active {
					if err := reserveMedia(ctx, tx, u.UserID, u.Size, false); err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE media_assets SET released_at=? WHERE path=?`, u.CreatedAt, existing.MediaPath); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM upload_parts WHERE upload_id=?`, existing.ID); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE upload_sessions SET status='receiving',media_path='',expires_at=? WHERE id=?`, u.ExpiresAt, existing.ID); err != nil {
					return err
				}
				existing.Status, existing.MediaPath, existing.ExpiresAt = "receiving", "", u.ExpiresAt
			}
			// Reusing a completed upload starts a fresh publication grace period.
			if existing.Status == "completed" {
				if _, err = tx.ExecContext(ctx, "UPDATE media_assets SET created_at=GREATEST(created_at,?) WHERE path=? AND released_at=0", u.CreatedAt, existing.MediaPath); err != nil {
					return err
				}
			}
			existing.Parts, err = uploadParts(ctx, tx, existing.ID)
			u = existing
			return err
		}
		if err != domain.ErrNotFound {
			return err
		}
		if err := uploadQuota(ctx, tx, u.UserID); err != nil {
			return err
		}
		if err := reserveMedia(ctx, tx, u.UserID, u.Size, false); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO upload_sessions (`+uploadFields+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, u.ID, u.UserID, u.Filename, u.Kind, u.MIME, u.Size, u.SHA256, u.ChunkSize, u.PartCount, u.Status, u.MediaPath, u.CreatedAt, u.ExpiresAt)
		return err
	})
	return u, err
}

func (s *Store) Upload(ctx context.Context, owner int64, id string) (domain.Upload, error) {
	u, err := scanUpload(s.db.QueryRowContext(ctx, "SELECT "+uploadFields+` FROM upload_sessions WHERE id=? AND user_id=?`, id, owner))
	if err != nil {
		return u, err
	}
	u.Parts, err = uploadParts(ctx, s.db, id)
	return u, err
}

func (s *Store) Uploads(ctx context.Context, owner, now int64) ([]domain.Upload, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+uploadFields+` FROM upload_sessions WHERE user_id=? AND status IN ('receiving','cancelling','expiring') ORDER BY created_at DESC,id LIMIT 3`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.Upload{}
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, u)
	}
	return items, rows.Err()
}

func (s *Store) MutateUpload(ctx context.Context, owner int64, id string, fn func(*domain.Upload) error) (domain.Upload, error) {
	return s.mutateUpload(ctx, owner, id, false, func(_ *sql.Tx, u *domain.Upload) error { return fn(u) })
}

func (s *Store) MutateUploadBudget(ctx context.Context, owner int64, id string, fn func(*domain.Upload) error) (domain.Upload, error) {
	return s.mutateUpload(ctx, owner, id, true, func(_ *sql.Tx, u *domain.Upload) error { return fn(u) })
}

func (s *Store) FinishUploadCleanup(ctx context.Context, owner int64, id string, files domain.UploadFiles) (bool, error) {
	changed := false
	_, err := s.mutateUpload(ctx, owner, id, true, func(tx *sql.Tx, u *domain.Upload) error {
		if u.Status != "cancelling" && u.Status != "expiring" {
			return nil
		}
		path, err := files.UploadResultPath(*u)
		if err != nil {
			return err
		}
		if _, err := files.MediaSize(owner, path); err == nil {
			// A failed repair can point at previously published media. A
			// reference or active ledger entry fences the file; keep the
			// reservation and pending state for reconciliation.
			protected, err := mediaIsReferenced(ctx, tx, path)
			if err != nil {
				return err
			}
			if !protected {
				err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM media_assets WHERE path=? AND (released_at=0 OR protected=TRUE))`, path).Scan(&protected)
			}
			if err != nil {
				return err
			}
			if protected {
				return fmt.Errorf("%w: unfinished upload result is referenced or registered", domain.ErrConflict)
			}
			if err := files.RemoveMedia(owner, path); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if u.Status == "cancelling" {
			u.Status = "cancelled"
		} else {
			u.Status = "expired"
		}
		changed = true
		return nil
	})
	return changed && err == nil, err
}

func (s *Store) mutateUpload(ctx context.Context, owner int64, id string, budget bool, fn func(*sql.Tx, *domain.Upload) error) (domain.Upload, error) {
	var u domain.Upload
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if budget {
			if err := lockMediaBudget(ctx, tx); err != nil {
				return err
			}
		}
		var err error
		u, err = scanUpload(tx.QueryRowContext(ctx, "SELECT "+uploadFields+` FROM upload_sessions WHERE id=? AND user_id=? FOR UPDATE`, id, owner))
		if err != nil {
			return err
		}
		u.Parts, err = uploadParts(ctx, tx, id)
		if err != nil {
			return err
		}
		before := len(u.Parts)
		previousStatus := u.Status
		if err = fn(tx, &u); err != nil {
			return err
		}
		if u.Status == "cancelled" || u.Status == "expired" {
			if previousStatus != u.Status {
				if !budget {
					return errors.New("media reservation transition requires budget lock")
				}
				if err = releaseMediaReservation(ctx, tx, u.UserID, u.Size); err != nil {
					return err
				}
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM upload_parts WHERE upload_id=?`, id); err != nil {
				return err
			}
			u.Parts = []domain.UploadPart{}
		} else {
			for _, p := range u.Parts[before:] {
				if _, err = tx.ExecContext(ctx, `INSERT INTO upload_parts (upload_id,part_number,size,sha256) VALUES (?,?,?,?)`, id, p.Number, p.Size, p.SHA256); err != nil {
					return err
				}
			}
		}
		if u.Status == "completed" && previousStatus != "completed" {
			if !budget {
				return errors.New("media asset transition requires budget lock")
			}
			if err = commitUploadAsset(ctx, tx, u); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE upload_sessions SET status=?,media_path=?,expires_at=? WHERE id=? AND user_id=?`, u.Status, u.MediaPath, u.ExpiresAt, id, owner)
		return err
	})
	return u, err
}

func (s *Store) ExpiredUploads(ctx context.Context, now int64, limit int) ([]domain.Upload, error) {
	if limit < 1 || limit > 100 {
		return nil, domain.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+uploadFields+` FROM upload_sessions WHERE cleanup_retry_at<=? AND ((status='receiving' AND expires_at<=?) OR status IN ('cancelling','expiring')) ORDER BY expires_at,id LIMIT ?`, now, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.Upload{}
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, u)
	}
	return items, rows.Err()
}

func (s *Store) DeferUploadCleanup(ctx context.Context, id string, now, until int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE upload_sessions SET cleanup_retry_at=? WHERE id=? AND ((status='receiving' AND expires_at<=?) OR status IN ('cancelling','expiring'))`, until, id, now)
	return err
}
