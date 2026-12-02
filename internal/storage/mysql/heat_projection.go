package mysql

import (
	"context"
	"database/sql"
	"flowfeed/internal/domain"
)

func (s *Store) HeatVersion(ctx context.Context) (int64, error) {
	var version int64
	err := s.db.QueryRowContext(ctx, `SELECT version FROM heat_projection WHERE singleton=1`).Scan(&version)
	return version, err
}

// HeatSnapshot uses a single MVCC snapshot: a version must never describe a
// different committed bucket set. Reads do not block the Kafka writer.
func (s *Store) HeatSnapshot(ctx context.Context, minute int64) (domain.HeatSnapshot, error) {
	snap := domain.HeatSnapshot{Minute: minute, Buckets: map[int64][]domain.Score{}}
	if minute < 59 {
		return snap, domain.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return snap, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, `SELECT version FROM heat_projection WHERE singleton=1`).Scan(&snap.Version); err != nil {
		return snap, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT h.minute_ms,h.video_id,h.score FROM heat_buckets h JOIN videos v ON v.id=h.video_id AND v.status='published' WHERE h.minute_ms>=? AND h.minute_ms<? ORDER BY h.minute_ms,h.video_id`, (minute-59)*60000, (minute+1)*60000)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var at int64
		var row domain.Score
		if err = rows.Scan(&at, &row.VideoID, &row.Score); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Buckets[at/60000] = append(snap.Buckets[at/60000], row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return snap, err
	}
	return snap, tx.Commit()
}
