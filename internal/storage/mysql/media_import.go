package mysql

import (
	"context"
	"fmt"

	"flowfeed/internal/domain"
)

// UntrackedMedia is read-only. Released paths are historical records, not
// import candidates. Existing assets don't take the global budget lock here.
func (s *Store) UntrackedMedia(ctx context.Context, files []domain.MediaAsset) ([]domain.MediaAsset, error) {
	var missing []domain.MediaAsset
	for i := 0; i < len(files); i += 200 {
		batch := files[i:min(i+200, len(files))]
		args := make([]any, len(batch))
		for j, f := range batch {
			args[j] = f.Path
		}
		matched, err := s.trackedMediaOwners(ctx, args)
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

func (s *Store) trackedMediaOwners(ctx context.Context, paths []any) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path,user_id FROM media_assets WHERE path IN (`+placeholders(len(paths))+`)`, paths...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := make(map[string]int64, len(paths))
	for rows.Next() {
		var path string
		var owner int64
		if err := rows.Scan(&path, &owner); err != nil {
			return nil, err
		}
		owners[path] = owner
	}
	return owners, rows.Err()
}
