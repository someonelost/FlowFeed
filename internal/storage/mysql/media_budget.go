package mysql

import (
	"context"
	"database/sql"
	"errors"

	"strata/internal/domain"
)

var _ domain.MediaBudgetRepository = (*Store)(nil)

func lockMediaBudget(ctx context.Context, tx *sql.Tx) error {
	var one int
	return tx.QueryRowContext(ctx, `SELECT singleton FROM media_budget WHERE singleton=1 FOR UPDATE`).Scan(&one)
}

// All calls take the singleton lock first. Counters include active reservations
// as well as completed assets, so finishing an upload cannot bypass admission.
func reserveMedia(ctx context.Context, tx *sql.Tx, owner, size int64, importing bool) error {
	if owner <= 0 || size < 0 || (size == 0 && !importing) {
		return domain.ErrInvalid
	}
	if !importing {
		if err := checkMediaAdmission(ctx, tx, owner, size); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO media_usage (user_id) VALUES (?)`, owner); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE media_usage SET used_bytes=used_bytes+?,object_count=object_count+1 WHERE user_id=?`, size, owner); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE media_budget SET used_bytes=used_bytes+?,object_count=object_count+1 WHERE singleton=1`, size)
	return err
}

func checkMediaAdmission(ctx context.Context, tx *sql.Tx, owner, size int64) error {
	if owner <= 0 || size <= 0 {
		return domain.ErrInvalid
	}
	var globalBytes, globalObjects, userBytes, userObjects int64
	if err := tx.QueryRowContext(ctx, `SELECT used_bytes,object_count FROM media_budget WHERE singleton=1`).Scan(&globalBytes, &globalObjects); err != nil {
		return err
	}
	err := tx.QueryRowContext(ctx, `SELECT used_bytes,object_count FROM media_usage WHERE user_id=?`, owner).Scan(&userBytes, &userObjects)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if size > domain.MediaUserBudget-userBytes || size > domain.MediaGlobalBudget-globalBytes || userObjects >= domain.MediaUserObjects || globalObjects >= domain.MediaGlobalObjects {
		return domain.ErrUploadQuota
	}
	return nil
}

func (s *Store) CheckMediaAdmission(ctx context.Context, owner, minimum int64) error {
	return s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		return checkMediaAdmission(ctx, tx, owner, minimum)
	})
}

func releaseMediaReservation(ctx context.Context, tx *sql.Tx, owner, size int64) error {
	result, err := tx.ExecContext(ctx, `UPDATE media_usage SET used_bytes=used_bytes-?,object_count=object_count-1 WHERE user_id=? AND used_bytes>=? AND object_count>=1`, size, owner, size)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return errors.New("media account ledger is inconsistent")
	}
	result, err = tx.ExecContext(ctx, `UPDATE media_budget SET used_bytes=used_bytes-?,object_count=object_count-1 WHERE singleton=1 AND used_bytes>=? AND object_count>=1`, size, size)
	if err != nil {
		return err
	}
	rows, err = result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return errors.New("media global ledger is inconsistent")
	}
	return nil
}

func activeMedia(ctx context.Context, tx *sql.Tx, owner int64, path string) (bool, error) {
	var storedOwner, released int64
	err := tx.QueryRowContext(ctx, `SELECT user_id,released_at FROM media_assets WHERE path=? FOR UPDATE`, path).Scan(&storedOwner, &released)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if storedOwner != owner {
		return false, domain.ErrForbidden
	}
	return released == 0, nil
}

func commitUploadAsset(ctx context.Context, tx *sql.Tx, u domain.Upload) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO media_assets (path,user_id,size,created_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE released_at=0,created_at=VALUES(created_at)`, u.MediaPath, u.UserID, u.Size, domain.NowMS())
	return err
}

// The caller holds the budget lock, in the same order as collection. An
// already-successful request returns its receipt without rechecking media.
func (s *Store) protectPublicationMedia(ctx context.Context, tx *sql.Tx, v domain.Video) error {
	if v.MediaPath == "" {
		return domain.ErrInvalid
	}
	for _, path := range []string{v.MediaPath, v.CoverPath} {
		if path == "" {
			continue
		}
		var owner, released int64
		err := tx.QueryRowContext(ctx, `SELECT user_id,released_at FROM media_assets WHERE path=? FOR UPDATE`, path).Scan(&owner, &released)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		if owner != v.AuthorID {
			return domain.ErrForbidden
		}
		if released != 0 {
			return domain.ErrNotFound
		}
		if s.publicationFileExists != nil && !s.publicationFileExists(v.AuthorID, path) {
			return domain.ErrNotFound
		}
		if _, err = tx.ExecContext(ctx, `UPDATE media_assets SET protected=TRUE WHERE path=?`, path); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) AdoptMedia(ctx context.Context, asset domain.MediaAsset, importing bool) error {
	return s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		if importing {
			// The preview may be stale. Recheck under the same budget lock
			// that transfers an upload reservation to its asset.
			missing, err := untrackedMedia(ctx, tx, []domain.MediaAsset{asset})
			if err != nil || len(missing) == 0 {
				return err
			}
		} else {
			active, err := activeMedia(ctx, tx, asset.UserID, asset.Path)
			if err != nil || active {
				return err
			}
		}
		if err := reserveMedia(ctx, tx, asset.UserID, asset.Size, importing); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO media_assets (path,user_id,size,created_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE released_at=0,size=VALUES(size),created_at=VALUES(created_at)`, asset.Path, asset.UserID, asset.Size, asset.CreatedAt)
		return err
	})
}

func (s *Store) ReleaseMedia(ctx context.Context, owner int64, path string, remove func() error) error {
	return s.releaseMedia(ctx, owner, path, 0, remove)
}

func (s *Store) CollectMedia(ctx context.Context, owner int64, path string, before int64, remove func() error) error {
	return s.releaseMedia(ctx, owner, path, before, remove)
}

// Keep unknown deletion dates protected. A re-upload can reuse a retired
// path without inheriting the references from its previous lifetime.
const noCurrentMediaRefs = `NOT EXISTS(SELECT 1 FROM videos v WHERE v.media_path=a.path
    AND (v.status<>'deleted' OR v.deleted_at=0 OR v.deleted_at>a.retired_at))
    AND NOT EXISTS(SELECT 1 FROM videos v WHERE v.cover_path=a.path
    AND (v.status<>'deleted' OR v.deleted_at=0 OR v.deleted_at>a.retired_at))`

func mediaIsReferenced(ctx context.Context, tx *sql.Tx, path string) (bool, error) {
	var referenced bool
	err := tx.QueryRowContext(ctx, `SELECT NOT (`+noCurrentMediaRefs+`)
        FROM (SELECT ? AS path,COALESCE((SELECT retired_at FROM media_assets WHERE path=?),0) AS retired_at) a`, path, path).Scan(&referenced)
	return referenced, err
}

func (s *Store) releaseMedia(ctx context.Context, owner int64, path string, before int64, remove func() error) error {
	return s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		referenced, err := mediaIsReferenced(ctx, tx, path)
		if err != nil {
			return err
		}
		if referenced {
			return domain.ErrConflict
		}
		var storedOwner, size, released, created int64
		var protected bool
		err = tx.QueryRowContext(ctx, `SELECT user_id,size,released_at,created_at,protected FROM media_assets WHERE path=? FOR UPDATE`, path).Scan(&storedOwner, &size, &released, &created, &protected)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		tracked := err == nil
		if tracked && storedOwner != owner {
			return domain.ErrForbidden
		}
		if tracked && (protected || released != 0) {
			return domain.ErrConflict
		}
		if before > 0 && (!tracked || created > before) {
			return domain.ErrConflict
		}
		if err = remove(); err != nil {
			return err
		}
		if !tracked || released != 0 {
			return nil
		}
		if err = releaseMediaReservation(ctx, tx, owner, size); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE media_assets SET released_at=? WHERE path=?`, domain.NowMS(), path)
		return err
	})
}

func (s *Store) ExpiredMedia(ctx context.Context, before, now int64, limit int) ([]domain.MediaAsset, error) {
	if limit < 1 || limit > 100 {
		return nil, domain.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT path,user_id,size,created_at FROM media_assets a WHERE a.protected=FALSE AND a.released_at=0 AND a.created_at<=? AND a.cleanup_retry_at<=? AND `+noCurrentMediaRefs+` ORDER BY created_at,path LIMIT ?`, before, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.MediaAsset{}
	for rows.Next() {
		var a domain.MediaAsset
		if err := rows.Scan(&a.Path, &a.UserID, &a.Size, &a.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

func (s *Store) DeferMediaCleanup(ctx context.Context, path string, created, until int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE media_assets SET cleanup_retry_at=? WHERE path=? AND created_at=? AND released_at=0 AND protected=FALSE`, until, path, created)
	return err
}

func (s *Store) MediaCleanupStats(ctx context.Context, now, cutoff int64) (int64, int64, int64, error) {
	var bytes, objects, ageMS int64
	err := s.db.QueryRowContext(ctx, `SELECT used_bytes,object_count,GREATEST(
		COALESCE(?-(SELECT MIN(expires_at) FROM upload_sessions
			WHERE (status='receiving' AND expires_at<=?) OR status IN ('cancelling','expiring')),0),
		COALESCE(?-(SELECT MIN(created_at) FROM media_assets a
			WHERE a.released_at=0 AND a.protected=FALSE AND a.created_at<=?
				AND `+noCurrentMediaRefs+`),0),0)
		FROM media_budget WHERE singleton=1`, now, now, cutoff, cutoff).Scan(&bytes, &objects, &ageMS)
	return bytes, objects, ageMS / 1000, err
}
