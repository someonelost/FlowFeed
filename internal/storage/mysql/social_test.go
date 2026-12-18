package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"strata/internal/domain"
)

func TestIntegrationDirectMessageIdempotencyScopeAndReadFence(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	a, b, _ := fixtureUsersVideo(t, s)
	stranger, err := s.CreateUser(ctx, domain.User{Username: "dm_stranger", DisplayName: "stranger", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SendDirectMessage(ctx, a.ID, b.ID, "hello", "first", domain.NowMS()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("stranger send: %v", err)
	}
	if rowsCount(t, s, `SELECT COUNT(*) FROM direct_messages`) != 0 {
		t.Fatal("unauthorized message persisted")
	}
	for _, pair := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
		if _, err = s.SetFollow(ctx, pair[0], pair[1], true); err != nil {
			t.Fatal(err)
		}
	}
	const clients = 8
	results := make(chan domain.DirectMessage, clients)
	errs := make(chan error, clients)
	var wg sync.WaitGroup
	for n := 0; n < clients; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := s.SendDirectMessage(ctx, a.ID, b.ID, "hello", "first", domain.NowMS())
			if err != nil {
				errs <- err
				return
			}
			results <- m
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	var first domain.DirectMessage
	for m := range results {
		if first.ID == 0 {
			first = m
		}
		if m.ID != first.ID {
			t.Fatal("duplicate send created another message")
		}
	}
	if t.Failed() || first.ID == 0 {
		t.FailNow()
	}
	if rowsCount(t, s, `SELECT COUNT(*) FROM direct_messages`) != 1 || rowsCount(t, s, `SELECT COUNT(*) FROM realtime_events`) != 2 {
		t.Fatal("message/realtime atomic idempotency failed")
	}
	if _, err = s.SendDirectMessage(ctx, a.ID, b.ID, "different", "first", domain.NowMS()); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("changed payload accepted", err)
	}
	if _, err = s.SendDirectMessage(ctx, a.ID, stranger.ID, "hello", "first", domain.NowMS()); !errors.Is(err, domain.ErrConflict) {
		t.Fatal("request retarget accepted", err)
	}
	if rows, err := s.DirectMessages(ctx, stranger.ID, a.ID, 0, 20); err != nil || len(rows) != 0 {
		t.Fatal("messages leaked", rows, err)
	}
	if count, err := s.UnreadMessages(ctx, b.ID); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if _, err = s.SendDirectMessage(ctx, b.ID, a.ID, "reply", "reply", domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	last, err := s.SendDirectMessage(ctx, a.ID, b.ID, "later", "later", domain.NowMS())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ReadDirectMessages(ctx, b.ID, a.ID, first.ID, domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	if count, err := s.UnreadMessages(ctx, b.ID); err != nil || count != 1 {
		t.Fatal("read fence consumed later message", count, err)
	}
	rows, err := s.Conversations(ctx, a.ID, 0, 20)
	if err != nil || len(rows) != 1 || rows[0].Peer.ID != b.ID || rows[0].LastMessage.ID != last.ID || rows[0].UnreadCount != 1 {
		t.Fatalf("conversation %+v %v", rows, err)
	}
	if count, err := s.UnreadMessages(ctx, stranger.ID); err != nil || count != 0 {
		t.Fatal("unread leaked", count, err)
	}
	beforeHead, err := s.RealtimeHead(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ReadDirectMessages(ctx, b.ID, a.ID, first.ID, domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	if head, _ := s.RealtimeHead(ctx, b.ID); head != beforeHead {
		t.Fatal("no-op read appended another event")
	}
	if _, err = s.SetFollow(ctx, a.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	replay, err := s.SendDirectMessage(ctx, a.ID, b.ID, "hello", "first", domain.NowMS())
	if err != nil || replay.ID != first.ID {
		t.Fatal("historical receipt replay lost", err)
	}
	if _, err = s.SendDirectMessage(ctx, a.ID, b.ID, "not allowed", "new", domain.NowMS()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("new non-mutual message accepted", err)
	}
}

func TestIntegrationReadWatermarkIncludesOlderPagesOnlyInIncomingDirection(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	a, b, _ := fixtureUsersVideo(t, s)
	for _, pair := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
		if _, err := s.SetFollow(ctx, pair[0], pair[1], true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SendDirectMessage(ctx, b.ID, a.ID, "reply", "reply", domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		if _, err := s.SendDirectMessage(ctx, a.ID, b.ID, "message", "batch-"+strconv.Itoa(i), domain.NowMS()); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.DirectMessages(ctx, b.ID, a.ID, 0, 30)
	if err != nil || len(page) != 30 {
		t.Fatalf("history size=%d err=%v", len(page), err)
	}
	if _, err = s.SendDirectMessage(ctx, a.ID, b.ID, "later", "later", domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	if err = s.ReadDirectMessages(ctx, b.ID, a.ID, page[0].ID, domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	for _, user := range []int64{a.ID, b.ID} {
		if n, err := s.UnreadMessages(ctx, user); err != nil || n != 1 {
			t.Fatalf("user %d unread=%d err=%v", user, n, err)
		}
	}
}

func TestIntegrationRealtimeCursorCommitOrderAndNotificationReads(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	a, b, _ := fixtureUsersVideo(t, s)
	first, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()
	if err = appendRealtime(ctx, first, a.ID, "message", "first", domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.transact(ctx, func(tx *sql.Tx) error {
			close(started)
			return appendRealtime(ctx, tx, a.ID, "message", "second", domain.NowMS())
		})
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("later cursor committed before prior transaction: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if head, err := s.RealtimeHead(ctx, a.ID); err != nil || head != 0 {
		t.Fatal("uncommitted head exposed", head, err)
	}
	if err = first.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	events, err := s.RealtimeEvents(ctx, a.ID, 0, 20)
	if err != nil || len(events) != 2 || events[0].ID != 1 || events[1].ID != 2 {
		t.Fatalf("cursor order %+v %v", events, err)
	}
	if rows, err := s.RealtimeEvents(ctx, b.ID, 0, 20); err != nil || len(rows) != 0 {
		t.Fatal("stream events leaked", rows, err)
	}
	if err = s.ApplyNotification(ctx, domain.Event{ID: "social-notification", Type: "follow.changed", OccurredAt: domain.NowMS(), Data: domain.EventData{ActorID: b.ID, TargetID: a.ID, Active: true}}); err != nil {
		t.Fatal(err)
	}
	head, _ := s.RealtimeHead(ctx, a.ID)
	if head != 3 {
		t.Fatal("notification and event not committed together", head)
	}
	var notification int64
	if err = s.db.QueryRowContext(ctx, `SELECT id FROM notifications WHERE user_id=?`, a.ID).Scan(&notification); err != nil {
		t.Fatal(err)
	}
	if err = s.MarkNotificationsRead(ctx, a.ID, []int64{notification}); err != nil {
		t.Fatal(err)
	}
	if next, _ := s.RealtimeHead(ctx, a.ID); next != 4 {
		t.Fatal("mark-read did not invalidate stream", next)
	}
	if err = s.ReadNotificationsThrough(ctx, a.ID, notification); err != nil {
		t.Fatal(err)
	}
	if next, _ := s.RealtimeHead(ctx, a.ID); next != 4 {
		t.Fatal("no-op fence read advanced cursor", next)
	}
	if err = s.ApplyNotification(ctx, domain.Event{ID: "social-notification", Type: "follow.changed", OccurredAt: domain.NowMS(), Data: domain.EventData{ActorID: b.ID, TargetID: a.ID, Active: true}}); err != nil {
		t.Fatal(err)
	}
	if next, _ := s.RealtimeHead(ctx, a.ID); next != 4 {
		t.Fatal("replayed event advanced cursor", next)
	}
}
