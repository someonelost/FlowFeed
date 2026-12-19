package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"path"
	"strings"

	"strata/internal/domain"
)

// UntrackedMedia is read-only. Released paths are historical records, not
// import candidates. Existing assets don't take the global budget lock here.
func (s *Store) UntrackedMedia(ctx context.Context, files []domain.MediaAsset) ([]domain.MediaAsset, error) {
	return untrackedMedia(ctx, s.db, files)
}

func untrackedMedia(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, files []domain.MediaAsset) ([]domain.MediaAsset, error) {
	var missing []domain.MediaAsset
	for i := 0; i < len(files); i += 200 {
		batch := files[i:min(i+200, len(files))]
		args := make([]any, len(batch))
		for j, f := range batch {
			args[j] = f.Path
		}
		// Look up deterministic results by session primary key, including
		// the window after rename and before media_assets registration.
		query := `SELECT path,user_id FROM media_assets WHERE path IN (` + placeholders(len(batch)) + `)`
		for _, f := range batch {
			name := path.Base(f.Path)
			id, ok := strings.CutPrefix(strings.TrimSuffix(name, path.Ext(name)), "upload-")
			if ok && len(id) == 32 {
				args = append(args, id)
			}
		}
		if n := len(args) - len(batch); n > 0 {
			query += ` UNION ALL SELECT ` + uploadResultSQL + `,user_id FROM upload_sessions u WHERE u.id IN (` + placeholders(n) + `)`
		}
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		matched, err := trackedMediaOwners(rows)
		if err != nil {
			return nil, err
		}
		for _, f := range batch {
			if owner, ok := matched[f.Path]; !ok {
				missing = append(missing, f)
			} else if owner != f.UserID {
				return nil, fmt.Errorf("media ledger ownership conflict: %w", domain.ErrConflict)
			}
		}
	}
	return missing, nil
}

func trackedMediaOwners(rows *sql.Rows) (map[string]int64, error) {
	defer rows.Close()
	owners := make(map[string]int64)
	for rows.Next() {
		var path string
		var owner int64
		if err := rows.Scan(&path, &owner); err != nil {
			return nil, err
		}
		if prior, ok := owners[path]; ok && prior != owner {
			return nil, domain.ErrConflict
		}
		owners[path] = owner
	}
	return owners, rows.Err()
}
