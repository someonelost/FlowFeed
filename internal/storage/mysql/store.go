package mysql

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	driver "github.com/go-sql-driver/mysql"
	"strata/internal/domain"
)

type Store struct {
	db                    *sql.DB
	realtimeNotifier      func(context.Context, int64)
	publicationFileExists func(int64, string) bool
	videoProbe            func(context.Context, int64, string) error
}

func New(db *sql.DB) *Store { return &Store{db: db} }

// SetPublicationFileCheck is called before serving, with the API's media store.
// Run the physical check under the same lock as asset collection.
func (s *Store) SetPublicationFileCheck(exists func(int64, string) bool) {
	s.publicationFileExists = exists
}

var _ domain.Repository = (*Store)(nil)

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

type scanner interface{ Scan(...any) error }
type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func mapError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	var me *driver.MySQLError
	if errors.As(err, &me) {
		switch me.Number {
		case 1062:
			return fmt.Errorf("%w: duplicate value", domain.ErrConflict)
		case 1452:
			return fmt.Errorf("%w: referenced record missing", domain.ErrNotFound)
		}
	}
	return err
}
func (s *Store) transact(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return mapError(err)
	}
	return mapError(tx.Commit())
}
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
func idArgs(ids []int64) []any {
	a := make([]any, len(ids))
	for i, id := range ids {
		a[i] = id
	}
	return a
}
func validPage(c domain.Cursor, limit int) bool {
	return limit > 0 && limit <= 1000 && c.ID >= 0 && c.Time >= 0 && ((c.ID == 0) == (c.Time == 0))
}
func newEvent(kind, target string, data domain.EventData, at int64) (domain.Event, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return domain.Event{}, err
	}
	return domain.Event{ID: hex.EncodeToString(b), Type: kind, Target: target, Data: data, OccurredAt: at}, nil
}
func eventJSON(e domain.Event) ([]byte, error) { e.Attempts = 0; return json.Marshal(e) }
func sameEventPayload(payload []byte, e domain.Event) bool {
	if digest, ok := compactedEventDigest(payload); ok {
		return digest == canonicalEventDigest(e)
	}
	var existing domain.Event
	if json.Unmarshal(payload, &existing) != nil {
		return false
	}
	existing.Attempts, e.Attempts = 0, 0
	return existing == e
}
func enqueue(ctx context.Context, ex executor, events []domain.Event) error {
	for _, event := range events {
		if event.ID == "" || len(event.ID) > 192 || event.Type == "" || (event.Target != "rabbit" && event.Target != "kafka") || event.OccurredAt <= 0 {
			return domain.ErrInvalid
		}
		payload, err := eventJSON(event)
		if err != nil {
			return err
		}
		// Deterministic continuations can retry. An immutable duplicate is a no-op;
		// a conflicting payload must fail instead of silently losing new work.
		_, err = ex.ExecContext(ctx, `INSERT INTO outbox (id,target,event_type,payload,created_at,next_at) VALUES (?,?,?,?,?,?)`, event.ID, event.Target, event.Type, payload, event.OccurredAt, domain.NowMS())
		if isDuplicate(err) {
			var old []byte
			if err = ex.QueryRowContext(ctx, `SELECT payload FROM outbox WHERE id=?`, event.ID).Scan(&old); err != nil {
				return err
			}
			if !sameEventPayload(old, event) {
				return domain.ErrConflict
			}
			continue
		}
		if err != nil {
			return mapError(err)
		}
	}
	return nil
}
func mutationEvents(kind string, data domain.EventData, at int64, behavior bool) ([]domain.Event, error) {
	e, err := newEvent(kind, "rabbit", data, at)
	if err != nil {
		return nil, err
	}
	events := []domain.Event{e}
	if behavior {
		b, err := newEvent("behavior.recorded", "kafka", data, at)
		if err != nil {
			return nil, err
		}
		events = append(events, b)
	}
	return events, nil
}
