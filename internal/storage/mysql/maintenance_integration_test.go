package mysql

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flowfeed/internal/domain"
	driver "github.com/go-sql-driver/mysql"
)

func retentionIntegrationStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("FLOWFEED_RETENTION_TEST_DSN")
	if dsn == "" {
		t.Skip("set FLOWFEED_RETENTION_TEST_DSN for the separately owned retention test database")
	}
	cfg, err := driver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.ToLower(cfg.DBName)
	if name == "flowfeed_test" || !strings.Contains(name, "retention") || !strings.Contains(name, "test") {
		t.Fatal("refusing retention tests without a separate retention/test database")
	}
	t.Setenv("FLOWFEED_TEST_DSN", dsn)
	return integrationStore(t)
}

func retentionExec(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func retentionOutbox(t *testing.T, s *Store, id string, at int64) domain.Event {
	t.Helper()
	event := retentionEvent()
	event.ID, event.OccurredAt = id, at
	if err := s.Enqueue(t.Context(), []domain.Event{event}); err != nil {
		t.Fatal(err)
	}
	return event
}

func retentionPayload(t *testing.T, s *Store, id string) []byte {
	t.Helper()
	var payload []byte
	if err := s.db.QueryRowContext(t.Context(), `SELECT payload FROM outbox WHERE id=?`, id).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestIntegrationMaintenancePreviewAndRetentionBoundaries(t *testing.T) {
	s := retentionIntegrationStore(t)
	author, _, video := fixtureUsersVideo(t, s)
	now := time.Now().Truncate(time.Millisecond)
	cutoff := now.Add(-7 * 24 * time.Hour).UnixMilli()
	old := cutoff - 1000
	for _, id := range []string{"old", "boundary", "pending", "leased", "terminal", "broken"} {
		retentionOutbox(t, s, id, old)
	}
	retentionExec(t, s, `UPDATE outbox SET delivered_at=? WHERE id IN ('old','leased','terminal','broken')`, old)
	retentionExec(t, s, `UPDATE outbox SET delivered_at=? WHERE id='boundary'`, cutoff)
	retentionExec(t, s, `UPDATE outbox SET lease_owner='held',lease_until=? WHERE id='leased'`, now.Add(time.Hour).UnixMilli())
	retentionExec(t, s, `UPDATE outbox SET terminal=TRUE WHERE id='terminal'`)
	retentionExec(t, s, `UPDATE outbox SET payload='{}' WHERE id='broken'`)
	for index, expiry := range []int64{old, cutoff, now.UnixMilli() - 1, now.Add(time.Hour).UnixMilli()} {
		retentionExec(t, s, `INSERT INTO sessions(token_hash,user_id,expires_at) VALUES (?,?,?)`, strings.Repeat(fmt.Sprintf("%x", index+1), 64), author.ID, expiry)
	}
	for _, row := range []struct {
		id       string
		received int64
		occurred int64
	}{{"old-behavior", old, old}, {"boundary-behavior", cutoff, old}, {"recent-exposure", old, now.Add(-time.Hour).UnixMilli()}} {
		retentionExec(t, s, `INSERT INTO behavior_events(event_id,video_id,actor_id,kind,duration_ms,delta,occurred_at,received_at) VALUES (?,?,?,'impression',0,1,?,?)`, row.id, video.ID, author.ID, row.occurred, row.received)
	}
	for _, minute := range []int64{old, cutoff, now.UnixMilli()} {
		retentionExec(t, s, `INSERT INTO heat_buckets(minute_ms,video_id,score) VALUES (?,?,1)`, minute, video.ID)
		retentionExec(t, s, `INSERT INTO behavior_contribution_windows(window_start,actor_id,video_id,kind) VALUES (?,?,?,'view')`, minute, author.ID, video.ID)
	}
	retentionExec(t, s, `INSERT INTO realtime_heads(user_id,last_id) VALUES (?,3)`, author.ID)
	for index, at := range []int64{old, cutoff, now.UnixMilli()} {
		retentionExec(t, s, `INSERT INTO realtime_events(user_id,id,kind,source_id,created_at) VALUES (?,?,'notification',?,?)`, author.ID, index+1, fmt.Sprintf("source-%d", index), at)
	}
	before := string(retentionPayload(t, s, "old"))
	options := MaintenanceOptions{Now: now, BatchSize: 100, MaxBatches: 3}
	preview, err := s.Maintain(t.Context(), options)
	if err != nil || preview.Apply || preview.CutoffMS != cutoff {
		t.Fatalf("preview %+v: %v", preview, err)
	}
	for name, area := range preview.Areas {
		if area.Changed != 0 || area.Batches != 1 || area.Eligible != 1 {
			t.Fatalf("preview %s %+v", name, area)
		}
	}
	if preview.Areas["outbox_payloads"].Skipped != 1 || string(retentionPayload(t, s, "old")) != before || rowsCount(t, s, `SELECT COUNT(*) FROM sessions`) != 4 || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_events`) != 3 {
		t.Fatal("preview changed rows or ignored unknown payload")
	}
	options.Apply = true
	report, err := s.Maintain(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	for name, area := range report.Areas {
		if area.Changed != 1 {
			t.Fatalf("apply %s %+v", name, area)
		}
	}
	if rowsCount(t, s, `SELECT COUNT(*) FROM behavior_contribution_windows WHERE window_start>=?`, cutoff) != 2 {
		t.Fatal("maintenance removed current or boundary contribution windows")
	}
	if _, ok := compactedEventDigest(retentionPayload(t, s, "old")); !ok {
		t.Fatal("old delivered event not compacted")
	}
	for _, id := range []string{"boundary", "pending", "leased", "terminal", "broken"} {
		if _, ok := compactedEventDigest(retentionPayload(t, s, id)); ok {
			t.Fatal("protected payload compacted", id)
		}
	}
	if rowsCount(t, s, `SELECT COUNT(*) FROM sessions`) != 3 || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_events`) != 2 || rowsCount(t, s, `SELECT COUNT(*) FROM heat_buckets`) != 2 || rowsCount(t, s, `SELECT COUNT(*) FROM realtime_events`) != 2 {
		t.Fatal("retention boundary deleted protected rows")
	}
	if rowsCount(t, s, `SELECT last_id FROM realtime_heads WHERE user_id=?`, author.ID) != 3 || rowsCount(t, s, `SELECT COUNT(*) FROM videos`) != 1 || rowsCount(t, s, `SELECT COUNT(*) FROM media_assets`) != 1 {
		t.Fatal("maintenance changed heads, business facts or media")
	}
}

func TestIntegrationMaintenanceBatchLimitAndSkipsUnverifiablePayload(t *testing.T) {
	s := retentionIntegrationStore(t)
	_, _, video := fixtureUsersVideo(t, s)
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour).UnixMilli()
	for index := 0; index < 5; index++ {
		retentionExec(t, s, `INSERT INTO behavior_events(event_id,video_id,actor_id,kind,duration_ms,delta,occurred_at,received_at) VALUES (?,?,1,'view',0,1,?,?)`, fmt.Sprintf("bounded-%d", index), video.ID, old, old)
	}
	options := MaintenanceOptions{Now: now, BatchSize: 2, MaxBatches: 2}
	preview, err := s.Maintain(t.Context(), options)
	if err != nil || preview.Areas["behavior_events"].Eligible != 2 || !preview.Areas["behavior_events"].MayRemain || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_events`) != 5 {
		t.Fatalf("bounded preview %+v: %v", preview, err)
	}
	options.Apply = true
	report, err := s.Maintain(t.Context(), options)
	if err != nil || report.Areas["behavior_events"].Changed != 4 || report.Areas["behavior_events"].Batches != 2 || !report.Areas["behavior_events"].MayRemain || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_events`) != 1 {
		t.Fatalf("bounded apply %+v: %v", report, err)
	}
	retentionOutbox(t, s, "a-invalid", old)
	retentionOutbox(t, s, "b-valid", old)
	retentionExec(t, s, `UPDATE outbox SET delivered_at=? WHERE id IN ('a-invalid','b-valid')`, old)
	retentionExec(t, s, `UPDATE outbox SET payload='{}' WHERE id='a-invalid'`)
	report, err = s.Maintain(t.Context(), MaintenanceOptions{Now: now, Apply: true, BatchSize: 1, MaxBatches: 1})
	area := report.Areas["outbox_payloads"]
	if err != nil || area.Skipped != 1 || area.Changed != 0 || area.Batches != 1 || !area.MayRemain {
		t.Fatalf("one-batch scan should report remaining work %+v: %v", area, err)
	}
	if _, ok := compactedEventDigest(retentionPayload(t, s, "b-valid")); ok {
		t.Fatal("single scan budget exceeded")
	}
	report, err = s.Maintain(t.Context(), MaintenanceOptions{Now: now, Apply: true, BatchSize: 1, MaxBatches: 2})
	area = report.Areas["outbox_payloads"]
	if err != nil || area.Skipped != 0 || area.Changed != 1 || area.Batches != 1 || area.MayRemain {
		t.Fatalf("second invocation did not advance past the review row %+v: %v", area, err)
	}
	if _, ok := compactedEventDigest(retentionPayload(t, s, "b-valid")); !ok {
		t.Fatal("unverifiable first row starved a valid later event")
	}
}

func TestIntegrationMaintenancePreservesReplayAndPublicationIdentity(t *testing.T) {
	s := retentionIntegrationStore(t)
	author, actor, video := fixtureUsersVideo(t, s)
	now := time.Now().Truncate(time.Millisecond)
	b := domain.Behavior{ID: "durable-behavior", ActorID: actor.ID, VideoID: video.ID, Kind: "view", OccurredAt: now.UnixMilli()}
	if err := s.RecordBehavior(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("behavior:%d:%s", actor.ID, b.ID)
	var event domain.Event
	if err := json.Unmarshal(retentionPayload(t, s, id), &event); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyBehavior(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	publish := domain.Video{AuthorID: author.ID, Title: "retained publication", MediaPath: video.MediaPath, PublishedAt: now.UnixMilli(), CreatedAt: now.UnixMilli()}
	first, err := s.CreateVideoOnce(t.Context(), publish, "retained-publication")
	if err != nil {
		t.Fatal(err)
	}
	retentionExec(t, s, `UPDATE outbox SET delivered_at=?`, now.UnixMilli())
	beforeOutbox := rowsCount(t, s, `SELECT COUNT(*) FROM outbox`)
	version := rowsCount(t, s, `SELECT version FROM heat_projection WHERE singleton=1`)
	report, err := s.Maintain(t.Context(), MaintenanceOptions{Now: now.Add(8 * 24 * time.Hour), Apply: true})
	if err != nil || report.Areas["outbox_payloads"].Changed != beforeOutbox || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_events`) != 0 || rowsCount(t, s, `SELECT COUNT(*) FROM heat_buckets`) != 0 {
		t.Fatalf("historical cleanup %+v: %v", report, err)
	}
	if err = s.Enqueue(t.Context(), []domain.Event{event}); err != nil {
		t.Fatal("same compacted identity rejected", err)
	}
	changed := event
	changed.Data.Duration++
	if err = s.Enqueue(t.Context(), []domain.Event{changed}); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("compacted conflicting payload accepted", err)
	}
	if err = s.ApplyBehavior(t.Context(), event); err != nil {
		t.Fatal("old consumed message replay failed", err)
	}
	if err = s.RecordBehavior(t.Context(), b); err != nil {
		t.Fatal("old request identity lost", err)
	}
	again, err := s.CreateVideoOnce(t.Context(), publish, "retained-publication")
	if err != nil || again.ID != first.ID {
		t.Fatalf("publication receipt lost %+v: %v", again, err)
	}
	if rowsCount(t, s, `SELECT views FROM video_counts WHERE video_id=?`, video.ID) != 1 || rowsCount(t, s, `SELECT version FROM heat_projection WHERE singleton=1`) != version || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_events`) != 0 || rowsCount(t, s, `SELECT COUNT(*) FROM heat_buckets`) != 0 || rowsCount(t, s, `SELECT COUNT(*) FROM outbox`) != beforeOutbox || rowsCount(t, s, `SELECT COUNT(*) FROM videos`) != 2 || rowsCount(t, s, `SELECT COUNT(*) FROM publish_requests`) != 1 {
		t.Fatal("maintenance or replay duplicated a durable effect")
	}
	if rowsCount(t, s, `SELECT COUNT(*) FROM consumer_inbox WHERE consumer='behavior'`) != 1 || rowsCount(t, s, `SELECT COUNT(*) FROM behavior_requests`) != 1 {
		t.Fatal("permanent dedup evidence removed")
	}
}

func TestIntegrationMaintenanceRollsBackFailedCurrentBatch(t *testing.T) {
	s := retentionIntegrationStore(t)
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour).UnixMilli()
	for _, id := range []string{"rollback-a", "rollback-b"} {
		retentionOutbox(t, s, id, old)
	}
	retentionExec(t, s, `UPDATE outbox SET delivered_at=?`, old)
	cfg, err := driver.ParseDSN(os.Getenv("FLOWFEED_RETENTION_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	connector, err := driver.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	fail.Store(true)
	db := sql.OpenDB(maintenanceFaultConnector{connector, &fail})
	t.Cleanup(func() { _ = db.Close() })
	s = New(db)
	report, err := s.Maintain(t.Context(), MaintenanceOptions{Now: now, Apply: true})
	if err == nil || report.Areas["outbox_payloads"].Changed != 0 {
		t.Fatalf("failed batch was reported committed %+v: %v", report, err)
	}
	for _, id := range []string{"rollback-a", "rollback-b"} {
		if _, ok := compactedEventDigest(retentionPayload(t, s, id)); ok {
			t.Fatal("partially failed batch was not rolled back", id)
		}
	}
	fail.Store(false)
	report, err = s.Maintain(t.Context(), MaintenanceOptions{Now: now, Apply: true})
	if err != nil || report.Areas["outbox_payloads"].Changed != 2 {
		t.Fatalf("failed batch could not resume safely %+v: %v", report, err)
	}
}

// The real MySQL transaction performs its first write before this connector
// injects a later SQL failure. No server settings or SUPER privilege is needed.
type maintenanceFaultConnector struct {
	sqldriver.Connector
	fail *atomic.Bool
}

func (c maintenanceFaultConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return maintenanceFaultConn{conn, c.fail}, nil
}

type maintenanceFaultConn struct {
	sqldriver.Conn
	fail *atomic.Bool
}

func (c maintenanceFaultConn) BeginTx(ctx context.Context, options sqldriver.TxOptions) (sqldriver.Tx, error) {
	return c.Conn.(sqldriver.ConnBeginTx).BeginTx(ctx, options)
}

func (c maintenanceFaultConn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	if c.fail.Load() && strings.HasPrefix(query, "UPDATE outbox SET payload=") && len(args) > 1 && args[1].Value == "rollback-b" {
		return nil, errors.New("injected second outbox SQL write failure")
	}
	return c.Conn.(sqldriver.ExecerContext).ExecContext(ctx, query, args)
}

func (c maintenanceFaultConn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return c.Conn.(sqldriver.QueryerContext).QueryContext(ctx, query, args)
}

func (c maintenanceFaultConn) ResetSession(ctx context.Context) error {
	return c.Conn.(sqldriver.SessionResetter).ResetSession(ctx)
}

func (c maintenanceFaultConn) IsValid() bool { return c.Conn.(sqldriver.Validator).IsValid() }
