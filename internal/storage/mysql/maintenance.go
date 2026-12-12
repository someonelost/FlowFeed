package mysql

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"flowfeed/internal/domain"
)

// MaintenanceOptions bounds each area's work independently. Dry-run previews
// one batch per area; applying may process at most MaxBatches per area.
type MaintenanceOptions struct {
	Apply      bool
	Retain     time.Duration
	BatchSize  int
	MaxBatches int
	Now        time.Time
}

type MaintenanceArea struct {
	Examined  int64 `json:"examined"`
	Eligible  int64 `json:"eligible"`
	Changed   int64 `json:"changed"`
	Skipped   int64 `json:"skipped_payloads"`
	Batches   int   `json:"batches"`
	MayRemain bool  `json:"may_remain"`
}

type MaintenanceReport struct {
	Apply      bool                       `json:"apply"`
	CutoffMS   int64                      `json:"cutoff_ms"`
	BatchSize  int                        `json:"batch_size"`
	MaxBatches int                        `json:"max_batches_per_area"`
	Areas      map[string]MaintenanceArea `json:"areas"`
}

func (o MaintenanceOptions) normalized() (MaintenanceOptions, error) {
	if o.Retain == 0 {
		o.Retain = 7 * 24 * time.Hour
	}
	if o.BatchSize == 0 {
		o.BatchSize = 100
	}
	if o.MaxBatches == 0 {
		o.MaxBatches = 1
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Retain < 48*time.Hour || o.BatchSize < 1 || o.BatchSize > 1000 || o.MaxBatches < 1 || o.MaxBatches > 100 || o.Now.Add(-o.Retain).UnixMilli() <= 0 {
		return o, fmt.Errorf("%w: maintenance requires retention >=48h, batch size 1..1000 and batches 1..100", domain.ErrInvalid)
	}
	return o, nil
}

// Maintain preserves business facts and permanent idempotency keys. Successful
// areas are committed batch by batch; an error returns the completed report and
// never describes a rolled-back current batch as changed.
func (s *Store) Maintain(ctx context.Context, options MaintenanceOptions) (MaintenanceReport, error) {
	o, err := options.normalized()
	if err != nil {
		return MaintenanceReport{}, err
	}
	cutoff := o.Now.Add(-o.Retain).UnixMilli()
	report := MaintenanceReport{Apply: o.Apply, CutoffMS: cutoff, BatchSize: o.BatchSize, MaxBatches: o.MaxBatches, Areas: make(map[string]MaintenanceArea)}
	for _, area := range []string{"outbox_payloads", "behavior_events", "behavior_contribution_windows", "heat_buckets", "sessions", "realtime_events"} {
		var total MaintenanceArea
		var outboxCursor outboxScanCursor
		for batch := 0; batch < o.MaxBatches; batch++ {
			var result MaintenanceArea
			if area == "outbox_payloads" {
				result, outboxCursor, err = s.compactOutboxBatch(ctx, o, cutoff, outboxCursor)
			} else {
				result, err = s.deleteMaintenanceBatch(ctx, o, cutoff, area)
			}
			if err != nil {
				report.Areas[area] = total
				return report, fmt.Errorf("maintenance %s: %w", area, err)
			}
			total.Examined += result.Examined
			total.Eligible += result.Eligible
			total.Changed += result.Changed
			total.Skipped += result.Skipped
			total.Batches++
			total.MayRemain = result.MayRemain || total.Skipped > 0
			if !o.Apply || !result.MayRemain {
				break
			}
		}
		report.Areas[area] = total
	}
	return report, nil
}

// The compact marker is deliberately disjoint from domain.Event. The canonical
// digest keeps immutable-payload comparisons valid without retaining its body.
type compactEvent struct {
	Version int    `json:"_flowfeed_compacted_event"`
	SHA256  string `json:"sha256"`
}

func canonicalEventDigest(event domain.Event) string {
	raw, _ := eventJSON(event) // Event contains no values that JSON cannot encode.
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func strictJSON(raw []byte, value any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value) == nil && decoder.Decode(new(any)) == io.EOF
}

func compactedEventDigest(raw []byte) (string, bool) {
	var marker compactEvent
	if !strictJSON(raw, &marker) || marker.Version != 1 || len(marker.SHA256) != 64 {
		return "", false
	}
	digest, err := hex.DecodeString(marker.SHA256)
	return marker.SHA256, err == nil && len(digest) == sha256.Size
}

func compactEventPayload(raw []byte, id, target, kind string, createdAt int64) ([]byte, bool) {
	var event domain.Event
	if !strictJSON(raw, &event) || event.ID != id || event.Target != target || event.Type != kind || event.OccurredAt != createdAt || event.ID == "" || event.Type == "" || (target != "rabbit" && target != "kafka") || createdAt <= 0 {
		return nil, false
	}
	result, _ := json.Marshal(compactEvent{Version: 1, SHA256: canonicalEventDigest(event)})
	canonical, _ := eventJSON(event)
	if len(result) >= len(canonical) {
		return nil, false
	}
	return result, true
}

type outboxScanCursor struct {
	id          string
	deliveredAt int64
	valid       bool
}

func (s *Store) compactOutboxBatch(ctx context.Context, o MaintenanceOptions, cutoff int64, cursor outboxScanCursor) (MaintenanceArea, outboxScanCursor, error) {
	var result MaintenanceArea
	next := cursor
	err := s.maintenanceBatch(ctx, o.Apply, func(ctx context.Context, tx *sql.Tx) error {
		query := `SELECT id,target,event_type,payload,created_at,delivered_at FROM outbox
 WHERE compaction_state=0 AND delivered_at<? AND created_at<? AND terminal=FALSE AND lease_owner='' AND lease_until<=?
 AND JSON_EXTRACT(payload,'$._flowfeed_compacted_event') IS NULL`
		args := []any{cutoff, cutoff, o.Now.UnixMilli()}
		if cursor.valid {
			query += ` AND (delivered_at>? OR (delivered_at=? AND id>?))`
			args = append(args, cursor.deliveredAt, cursor.deliveredAt, cursor.id)
		}
		query += ` ORDER BY delivered_at,id LIMIT ?`
		args = append(args, o.BatchSize+1)
		if o.Apply {
			query += ` FOR UPDATE SKIP LOCKED`
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		type candidate struct {
			id      string
			payload []byte
		}
		var candidates []candidate
		var review []string
		for rows.Next() {
			var id, target, kind string
			var payload []byte
			var createdAt, deliveredAt int64
			if err = rows.Scan(&id, &target, &kind, &payload, &createdAt, &deliveredAt); err != nil {
				rows.Close()
				return err
			}
			if result.Examined == int64(o.BatchSize) {
				result.MayRemain = true
				continue
			}
			result.Examined++
			next = outboxScanCursor{id: id, deliveredAt: deliveredAt, valid: true}
			compacted, ok := compactEventPayload(payload, id, target, kind, createdAt)
			if !ok {
				result.Skipped++
				review = append(review, id)
				continue
			}
			result.Eligible++
			candidates = append(candidates, candidate{id, compacted})
		}
		err = rows.Err()
		rows.Close()
		if err != nil || !o.Apply {
			return err
		}
		for _, id := range review {
			if _, err := tx.ExecContext(ctx, `UPDATE outbox SET compaction_state=2 WHERE id=?`, id); err != nil {
				return err
			}
		}
		for _, candidate := range candidates {
			changed, err := tx.ExecContext(ctx, `UPDATE outbox SET payload=?,compaction_state=1 WHERE id=? AND delivered_at<? AND created_at<? AND terminal=FALSE AND lease_owner='' AND lease_until<=?`, candidate.payload, candidate.id, cutoff, cutoff, o.Now.UnixMilli())
			if err != nil {
				return err
			}
			n, err := changed.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("outbox payload eligibility changed while locked")
			}
			result.Changed++
		}
		return nil
	})
	return result, next, err
}

type maintenanceSpec struct {
	table, timestamp string
	keys             []string
}

// All identifiers are compile-time choices, never caller-supplied SQL.
func deleteMaintenanceSpec(area string) (maintenanceSpec, bool) {
	switch area {
	case "behavior_events":
		return maintenanceSpec{area, "received_at", []string{"event_id"}}, true
	case "behavior_contribution_windows":
		return maintenanceSpec{area, "window_start", []string{"window_start", "actor_id", "video_id", "kind"}}, true
	case "heat_buckets":
		return maintenanceSpec{area, "minute_ms", []string{"minute_ms", "video_id"}}, true
	case "sessions":
		return maintenanceSpec{area, "expires_at", []string{"token_hash"}}, true
	case "realtime_events":
		return maintenanceSpec{area, "created_at", []string{"user_id", "id"}}, true
	default:
		return maintenanceSpec{}, false
	}
}

func (s *Store) deleteMaintenanceBatch(ctx context.Context, o MaintenanceOptions, cutoff int64, area string) (MaintenanceArea, error) {
	spec, ok := deleteMaintenanceSpec(area)
	if !ok {
		return MaintenanceArea{}, domain.ErrInvalid
	}
	var result MaintenanceArea
	err := s.maintenanceBatch(ctx, o.Apply, func(ctx context.Context, tx *sql.Tx) error {
		keys := strings.Join(spec.keys, ",")
		predicate := spec.timestamp + "<?"
		cutoffs := []any{cutoff}
		if area == "behavior_events" {
			// Keep recent exposure even if inconsistent old ingestion metadata was
			// imported; recommendation exclusion depends on occurred_at.
			predicate += " AND occurred_at<?"
			cutoffs = append(cutoffs, cutoff)
		}
		order := keys
		if spec.keys[0] != spec.timestamp {
			order = spec.timestamp + "," + keys
		}
		query := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY %s LIMIT ?", keys, spec.table, predicate, order)
		if o.Apply {
			query += ` FOR UPDATE SKIP LOCKED`
		}
		selectArgs := append(append([]any(nil), cutoffs...), o.BatchSize+1)
		rows, err := tx.QueryContext(ctx, query, selectArgs...)
		if err != nil {
			return err
		}
		var args []any
		for rows.Next() {
			values, pointers := make([]any, len(spec.keys)), make([]any, len(spec.keys))
			for index := range values {
				pointers[index] = &values[index]
			}
			if err = rows.Scan(pointers...); err != nil {
				rows.Close()
				return err
			}
			if result.Examined == int64(o.BatchSize) {
				result.MayRemain = true
				continue
			}
			result.Examined++
			result.Eligible++
			// Clone []byte driver values before advancing rows.
			for _, value := range values {
				if raw, ok := value.([]byte); ok {
					value = append([]byte(nil), raw...)
				}
				args = append(args, value)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil || !o.Apply || len(args) == 0 {
			return err
		}
		expression, tuple := keys, "?"
		if len(spec.keys) > 1 {
			expression = "(" + keys + ")"
			tuple = "(" + placeholders(len(spec.keys)) + ")"
		}
		in := strings.TrimSuffix(strings.Repeat(tuple+",", int(result.Eligible)), ",")
		query = fmt.Sprintf("DELETE FROM %s WHERE %s IN (%s) AND %s", spec.table, expression, in, predicate)
		args = append(args, cutoffs...)
		changed, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		result.Changed, err = changed.RowsAffected()
		if err == nil && result.Changed != result.Eligible {
			return fmt.Errorf("maintenance eligibility changed while locked")
		}
		return err
	})
	return result, err
}

func (s *Store) maintenanceBatch(ctx context.Context, apply bool, operation func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: !apply})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = operation(ctx, tx); err != nil {
		return err
	}
	if !apply {
		return tx.Rollback()
	}
	return tx.Commit()
}
