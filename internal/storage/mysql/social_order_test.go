package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
	mysqlDriver "github.com/go-sql-driver/mysql"
)

// Observe the actual SQL-driver boundary while retaining a real MySQL
// transaction. The test can prove whether an effect ID was allocated before a
// blocked head lock, without sleep-based assumptions about goroutine progress.
type socialObservingConnector struct {
	driver.Connector
	beforeExec func(string)
}

func (c socialObservingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return socialObservingConn{conn, c.beforeExec}, nil
}

type socialObservingConn struct {
	driver.Conn
	beforeExec func(string)
}

func (c socialObservingConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.beforeExec(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
func (c socialObservingConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}
func (c socialObservingConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, options)
}

func socialObservedStore(t *testing.T, entered chan struct{}) *Store {
	t.Helper()
	cfg, err := mysqlDriver.ParseDSN(os.Getenv("FLOWFEED_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysqlDriver.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	db := sql.OpenDB(socialObservingConnector{connector, func(q string) {
		if strings.Contains(q, "INSERT INTO realtime_heads") {
			once.Do(func() { close(entered) })
		}
	}})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func socialNextID(t *testing.T, s *Store, table string) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, `SET SESSION information_schema_stats_expiry=0`); err != nil {
		t.Fatal(err)
	}
	var next int64
	if err = conn.QueryRowContext(ctx, `SELECT COALESCE(AUTO_INCREMENT,1) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?`, table).Scan(&next); err != nil {
		t.Fatal(err)
	}
	return next
}

func TestIntegrationMessageEffectIDAllocationPrecedesCommitInOrder(t *testing.T) {
	s := integrationStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b, _ := fixtureUsersVideo(t, s)
	for _, pair := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
		if _, err := s.SetFollow(ctx, pair[0], pair[1], true); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()
	if err = lockRealtimeUsers(ctx, first, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	next := socialNextID(t, s, "direct_messages")
	entered := make(chan struct{})
	other := socialObservedStore(t, entered)
	type outcome struct {
		message domain.DirectMessage
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		m, err := other.SendDirectMessage(ctx, a.ID, b.ID, "second", "ordered-second", domain.NowMS())
		done <- outcome{m, err}
	}()
	select {
	case <-entered:
	case result := <-done:
		t.Fatalf("second did not reach serialization lock: %v", result.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if current := socialNextID(t, s, "direct_messages"); current != next {
		t.Fatalf("later transaction allocated message ID while first owner lock was held: before=%d after=%d", next, current)
	}
	result, err := first.ExecContext(ctx, `INSERT INTO direct_messages(sender_id,recipient_id,request_id,body,created_at) VALUES(?,?,?,?,?)`, a.ID, b.ID, "ordered-first", "first", domain.NowMS())
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err = appendMessageRealtime(ctx, first, a.ID, b.ID, "ordered-first", domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	if err = first.Commit(); err != nil {
		t.Fatal(err)
	}
	second := <-done
	if second.err != nil {
		t.Fatal(second.err)
	}
	if second.message.ID <= firstID {
		t.Fatalf("message IDs disagreed with commit order: first=%d second=%d", firstID, second.message.ID)
	}
	page, err := s.DirectMessages(ctx, b.ID, a.ID, 0, 1)
	if err != nil || len(page) != 1 || page[0].ID != second.message.ID {
		t.Fatalf("latest page %+v %v", page, err)
	}
	older, err := s.DirectMessages(ctx, b.ID, a.ID, page[0].ID, 1)
	if err != nil || len(older) != 1 || older[0].ID != firstID {
		t.Fatalf("cursor skipped first committed message %+v %v", older, err)
	}
	if err = s.ReadDirectMessages(ctx, b.ID, a.ID, firstID, domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	if unread, err := s.UnreadMessages(ctx, b.ID); err != nil || unread != 1 {
		t.Fatal("read fence crossed commit order", unread, err)
	}
}

func TestIntegrationNotificationEffectIDAllocationPrecedesCommitInOrder(t *testing.T) {
	s := integrationStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, b, _ := fixtureUsersVideo(t, s)
	first, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()
	if err = lockRealtimeUsers(ctx, first, a.ID); err != nil {
		t.Fatal(err)
	}
	next := socialNextID(t, s, "notifications")
	entered := make(chan struct{})
	other := socialObservedStore(t, entered)
	done := make(chan error, 1)
	go func() {
		done <- other.ApplyNotification(ctx, domain.Event{ID: "ordered-second", Type: "follow.changed", OccurredAt: domain.NowMS(), Data: domain.EventData{ActorID: b.ID, TargetID: a.ID, Active: true}})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("second notification did not reach serialization lock: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if current := socialNextID(t, s, "notifications"); current != next {
		t.Fatalf("later transaction allocated notification ID before its serialization lock: before=%d after=%d", next, current)
	}
	result, err := first.ExecContext(ctx, `INSERT INTO notifications(user_id,actor_id,kind,created_at) VALUES(?,?,?,?)`, a.ID, b.ID, "follow", domain.NowMS())
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err = appendRealtimeLocked(ctx, first, a.ID, "notification", "ordered-first", domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	if err = first.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	page, err := s.Notifications(ctx, a.ID, 0, 1)
	if err != nil || len(page) != 1 || page[0].ID <= firstID {
		t.Fatalf("notification page %+v %v", page, err)
	}
	older, err := s.Notifications(ctx, a.ID, page[0].ID, 1)
	if err != nil || len(older) != 1 || older[0].ID != firstID {
		t.Fatalf("notification cursor skipped committed row %+v %v", older, err)
	}
	if err = s.ReadNotificationsThrough(ctx, a.ID, firstID); err != nil {
		t.Fatal(err)
	}
	summary, err := s.NotificationSummary(ctx, a.ID)
	if err != nil || summary.UnreadCount != 1 {
		t.Fatal("notification read fence crossed commit order", summary, err)
	}
}
