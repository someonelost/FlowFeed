package mysql

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"strata/internal/domain"
)

const MediaRetention = 7 * 24 * time.Hour

// A protected asset was published at least once. Check both uses independently
// so the media and cover reference indexes remain usable.
const retiredWhere = `a.protected=TRUE AND a.released_at=0 AND a.created_at<=?
    AND NOT EXISTS(SELECT 1 FROM videos v WHERE v.media_path=a.path
        AND (v.status<>'deleted' OR v.deleted_at=0 OR v.deleted_at>?))
    AND NOT EXISTS(SELECT 1 FROM videos v WHERE v.cover_path=a.path
        AND (v.status<>'deleted' OR v.deleted_at=0 OR v.deleted_at>?))
    AND (EXISTS(SELECT 1 FROM videos v WHERE v.media_path=a.path AND v.deleted_at>a.retired_at)
        OR EXISTS(SELECT 1 FROM videos v WHERE v.cover_path=a.path AND v.deleted_at>a.retired_at))`

// UnknownDeletionReport is informational only. Missing dates never imply eligibility.
type UnknownDeletionReport struct {
	Files int64 `json:"blocked_files"`
	Bytes int64 `json:"blocked_bytes"`
}

func (s *Store) UnknownDeletionStats(ctx context.Context) (UnknownDeletionReport, error) {
	var report UnknownDeletionReport
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(a.size),0)
 FROM media_assets a WHERE a.protected=TRUE AND a.released_at=0
 AND (EXISTS(SELECT 1 FROM videos WHERE media_path=a.path AND status='deleted' AND deleted_at=0)
   OR EXISTS(SELECT 1 FROM videos WHERE cover_path=a.path AND status='deleted' AND deleted_at=0))
 AND NOT EXISTS(SELECT 1 FROM videos WHERE media_path=a.path AND status<>'deleted')
 AND NOT EXISTS(SELECT 1 FROM videos WHERE cover_path=a.path AND status<>'deleted')`).Scan(&report.Files, &report.Bytes)
	return report, err
}

type RetiredReport struct {
	Apply      bool  `json:"apply"`
	CutoffMS   int64 `json:"cutoff_ms"`
	Candidates int   `json:"candidates"`
	Bytes      int64 `json:"candidate_bytes"`
	Released   int   `json:"released"`
	MayRemain  bool  `json:"may_remain"`
}

// RetiredMedia is deliberately separate from ordinary maintenance. Each file
// commits independently and a retry tolerates an already absent local file.
func (s *Store) RetiredMedia(ctx context.Context, options MaintenanceOptions, remove func(int64, string) error) (RetiredReport, error) {
	o, err := options.normalized()
	if err != nil || o.Retain < MediaRetention || (o.Apply && remove == nil) {
		return RetiredReport{}, domain.ErrInvalid
	}
	cutoff := o.Now.Add(-o.Retain).UnixMilli()
	report := RetiredReport{Apply: o.Apply, CutoffMS: cutoff}
	for range o.MaxBatches {
		rows, err := s.db.QueryContext(ctx, `SELECT a.path,a.size FROM media_assets a WHERE `+retiredWhere+` ORDER BY a.created_at,a.path LIMIT ?`, cutoff, cutoff, cutoff, o.BatchSize)
		if err != nil {
			return report, err
		}
		var paths []string
		for rows.Next() {
			var path string
			var size int64
			if err = rows.Scan(&path, &size); err != nil {
				rows.Close()
				return report, err
			}
			paths = append(paths, path)
			report.Bytes += size
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return report, err
		}
		report.Candidates += len(paths)
		report.MayRemain = len(paths) == o.BatchSize
		if !o.Apply {
			break
		}
		for _, path := range paths {
			changed, err := s.retireOne(ctx, path, cutoff, remove)
			if err != nil {
				return report, err
			}
			if changed {
				report.Released++
			}
		}
		if !report.MayRemain {
			break
		}
	}
	return report, nil
}

func (s *Store) retireOne(ctx context.Context, path string, cutoff int64, remove func(int64, string) error) (bool, error) {
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		var owner, size int64
		err := tx.QueryRowContext(ctx, `SELECT a.user_id,a.size FROM media_assets a WHERE a.path=? AND `+retiredWhere+` FOR UPDATE`, path, cutoff, cutoff, cutoff).Scan(&owner, &size)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = releaseMediaReservation(ctx, tx, owner, size); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE media_assets SET released_at=?,retired_at=?,protected=FALSE WHERE path=?`, domain.NowMS(), cutoff, path); err != nil {
			return err
		}
		if err = remove(owner, path); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed && err == nil, err
}

// InboxStats counts overlapping reasons without changing delivery history.
func (s *Store) InboxStats(ctx context.Context) (map[string]int64, error) {
	var total, inactive, deleted, stale int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(*)-COUNT(f.author_id),COUNT(*)-COUNT(v.id),
        COUNT(*)-COUNT(IF(f.author_id IS NOT NULL AND v.id IS NOT NULL,1,NULL))
        FROM feed_inbox i LEFT JOIN follows f ON f.follower_id=i.user_id AND f.author_id=i.author_id AND f.active=TRUE
        LEFT JOIN videos v ON v.id=i.video_id AND v.status='published'`).Scan(&total, &inactive, &deleted, &stale)
	return map[string]int64{"total": total, "inactive": inactive, "unpublished": deleted, "stale": stale}, err
}
