package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

func TestOutboxTargetRejectsUnsupportedTargetBeforeAccessingDatabase(t *testing.T) {
	s := &Store{}
	for _, target := range []string{"", "all", "Rabbit", "rabbit' OR 1=1"} {
		if _, err := s.ClaimOutboxTarget(context.Background(), "owner", target, 1, domain.NowMS()+30000); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("target %q: %v", target, err)
		}
	}
}

func TestIntegrationOutboxTargetClaimsAreAtomicAndOwnerScoped(t *testing.T) {
	s := integrationStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var events []domain.Event
	for _, target := range []string{"rabbit", "kafka"} {
		for index := 0; index < 4; index++ {
			events = append(events, domain.Event{ID: fmt.Sprintf("%s-%d", target, index), Target: target, Type: "target.fixture", OccurredAt: domain.NowMS()})
		}
	}
	if err := s.Enqueue(ctx, events); err != nil {
		t.Fatal(err)
	}
	type claimed struct {
		owner string
		rows  []domain.Event
		err   error
	}
	seen := map[string]bool{}
	var acquired []claimed
	empty := 0
	// SKIP LOCKED is allowed to return no row during contention. A production
	// slot polls again; verify bounded eventual progress and unique live leases
	// rather than promising that every one-shot concurrent claim is nonempty.
	for round := 0; round < 8 && len(acquired) < 4; round++ {
		start := make(chan struct{})
		results := make(chan claimed, 4)
		var group sync.WaitGroup
		for index := 0; index < 4; index++ {
			owner := fmt.Sprintf("rabbit-lane-%d", index)
			group.Add(1)
			go func() {
				defer group.Done()
				<-start
				rows, err := s.ClaimOutboxTarget(ctx, owner, "rabbit", 1, domain.NowMS()+30000)
				results <- claimed{owner, rows, err}
			}()
		}
		close(start)
		group.Wait()
		close(results)
		for result := range results {
			if result.err != nil || len(result.rows) > 1 {
				t.Fatalf("claim: %#v %v", result.rows, result.err)
			}
			if len(result.rows) == 0 {
				empty++
				continue
			}
			e := result.rows[0]
			if e.Target != "rabbit" || !strings.HasPrefix(e.ID, "rabbit-") || seen[e.ID] {
				t.Fatalf("cross-target or duplicate lease: %#v", e)
			}
			seen[e.ID] = true
			acquired = append(acquired, result)
		}
	}
	if len(acquired) != 4 {
		t.Fatalf("target slots did not progress after bounded polling: acquired=%d empty=%d", len(acquired), empty)
	}
	t.Logf("four unique Rabbit leases acquired; transient empty claims=%d", empty)
	for _, result := range acquired {
		e := result.rows[0]
		if err := s.AckOutbox(ctx, e.ID, "different-owner"); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("stolen target ACK: %v", err)
		}
		if err := s.FailOutbox(ctx, e.ID, "different-owner", "stolen", domain.NowMS()); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("stolen target failure: %v", err)
		}
		if err := s.AckOutbox(ctx, e.ID, result.owner); err != nil {
			t.Fatal(err)
		}
	}
	// Legacy unrestricted claims retain their contract and see only unleased work.
	remaining, err := s.ClaimOutbox(ctx, "legacy", 10, domain.NowMS()+30000)
	if err != nil || len(remaining) != 4 {
		t.Fatalf("legacy claim: %#v %v", remaining, err)
	}
	for _, event := range remaining {
		if event.Target != "kafka" {
			t.Fatalf("already acknowledged rabbit event returned: %#v", event)
		}
	}
}

func TestIntegrationOutboxTargetSkipsLockedOtherBrokerAndExpiredOwner(t *testing.T) {
	s := integrationStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Enqueue(ctx, []domain.Event{
		{ID: "a-rabbit", Target: "rabbit", Type: "fixture", OccurredAt: domain.NowMS()},
		{ID: "b-kafka", Target: "kafka", Type: "fixture", OccurredAt: domain.NowMS()},
	}); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM outbox WHERE id='a-rabbit' FOR UPDATE`).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	skipped, err := s.ClaimOutboxTarget(ctx, "rabbit-skip", "rabbit", 1, domain.NowMS()+30000)
	if err != nil || len(skipped) != 0 {
		t.Fatalf("a target with every candidate locked must be temporarily empty: %#v %v", skipped, err)
	}
	rows, err := s.ClaimOutboxTarget(ctx, "kafka-old", "kafka", 1, domain.NowMS()+30000)
	if err != nil || len(rows) != 1 || rows[0].ID != "b-kafka" {
		t.Fatalf("locked Rabbit row held up Kafka: %#v %v", rows, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE outbox SET lease_until=? WHERE id='b-kafka'`, domain.NowMS()-1); err != nil {
		t.Fatal(err)
	}
	rows, err = s.ClaimOutboxTarget(ctx, "kafka-new", "kafka", 1, domain.NowMS()+30000)
	if err != nil || len(rows) != 1 || rows[0].ID != "b-kafka" {
		t.Fatalf("expired target lease not reclaimed: %#v %v", rows, err)
	}
	if err := s.AckOutbox(ctx, "b-kafka", "kafka-old"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expired owner acknowledged reclaimed work: %v", err)
	}
	if err := s.AckOutbox(ctx, "b-kafka", "kafka-new"); err != nil {
		t.Fatal(err)
	}
	rabbit, err := s.ClaimOutboxTarget(ctx, "rabbit", "rabbit", 1, domain.NowMS()+30000)
	if err != nil || len(rabbit) != 1 || rabbit[0].ID != "a-rabbit" {
		t.Fatalf("Rabbit work lost: %#v %v", rabbit, err)
	}
}

func TestIntegrationOutboxTargetLimitDoesNotLockEveryCandidate(t *testing.T) {
	s := integrationStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var events []domain.Event
	for index := 0; index < 8; index++ {
		events = append(events, domain.Event{ID: fmt.Sprintf("rabbit-%d", index), Target: "rabbit", Type: "fixture", OccurredAt: domain.NowMS()})
	}
	if err := s.Enqueue(ctx, events); err != nil {
		t.Fatal(err)
	}
	query, args := outboxClaimSQL("rabbit", domain.NowMS(), 1)
	plan, err := s.db.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	columns, err := plan.Columns()
	if err != nil {
		plan.Close()
		t.Fatal(err)
	}
	for plan.Next() {
		values := make([]sql.RawBytes, len(columns))
		pointers := make([]any, len(values))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := plan.Scan(pointers...); err != nil {
			plan.Close()
			t.Fatal(err)
		}
		var key, extra string
		for index, column := range columns {
			switch column {
			case "key":
				key = string(values[index])
			case "Extra":
				extra = string(values[index])
			}
		}
		t.Logf("target claim EXPLAIN key=%s extra=%s", key, extra)
		if key != "ix_outbox_target_due" || strings.Contains(strings.ToLower(extra), "filesort") {
			t.Errorf("claim lost ordered access path: key=%s extra=%s", key, extra)
		}
	}
	if err := plan.Err(); err != nil {
		plan.Close()
		t.Fatal(err)
	}
	plan.Close()
	// Keep the first SELECT transaction open after it returns LIMIT 1. Another
	// slot should be able to lease a different ordered candidate. A filesort may
	// scan and retain locks on all matching rows, serializing otherwise free slots.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id, target, kind string
	var at int64
	var payload []byte
	var attempts int
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&id, &target, &kind, &at, &payload, &attempts); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ClaimOutboxTarget(ctx, "second-slot", "rabbit", 1, domain.NowMS()+30000)
	if err != nil || len(rows) != 1 || rows[0].ID == id {
		t.Fatalf("LIMIT 1 retained too-wide candidate locks: first=%s second=%#v error=%v", id, rows, err)
	}
}
