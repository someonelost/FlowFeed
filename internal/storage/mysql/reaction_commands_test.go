package mysql

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"strata/internal/domain"
	"strata/internal/feed"
)

func TestIntegrationReactionCompletionNeverPredatesRequest(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	_, actor, video := fixtureUsersVideo(t, s)
	for _, apply := range []bool{false, true} {
		c, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "clock-"+strconv.FormatBool(apply))
		if err != nil {
			t.Fatal(err)
		}
		// Model a later timestamp on the command which won the row lock first.
		c.RequestedAt += 60000
		if _, err := s.db.ExecContext(ctx, "UPDATE reaction_commands SET requested_at=? WHERE id=?", c.RequestedAt, c.ID); err != nil {
			t.Fatal(err)
		}
		if apply {
			err = s.ApplyReactionCommand(ctx, commandEvent(c))
		} else {
			_, err = s.AcceptReaction(ctx, "like", actor.ID, video.ID, false, "clock-replace")
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.ReactionCommand(ctx, actor.ID, c.ID)
		if err != nil || got.Status == "pending" || got.CompletedAt < got.RequestedAt {
			t.Fatalf("command %+v: %v", got, err)
		}
	}
}

func TestIntegrationReactionCommandAcceptsBeforeFactAndReadsOwnIntent(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, actor, video := fixtureUsersVideo(t, s)
	c, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "request-one")
	if err != nil || c.Status != "pending" || c.Version != 1 {
		t.Fatalf("accept %+v %v", c, err)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM reactions WHERE user_id=?", actor.ID); n != 0 {
		t.Fatal("request synchronously wrote facts")
	}
	own, err := s.Reactions(ctx, actor.ID, []int64{video.ID})
	if err != nil || !own[video.ID].Liked {
		t.Fatalf("intent %+v %v", own, err)
	}
	again, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "request-one")
	if err != nil || again.ID != c.ID || again.Version != 1 {
		t.Fatalf("retry %+v %v", again, err)
	}
	if _, err = s.AcceptReaction(ctx, "like", actor.ID, video.ID, false, "request-one"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("identity conflict %v", err)
	}
	if _, err = s.ReactionCommand(ctx, actor.ID+100, c.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("owner isolation %v", err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(c)); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(c)); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReactionCommand(ctx, actor.ID, c.ID)
	if err != nil || got.Status != "applied" {
		t.Fatalf("completion %+v %v", got, err)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM reactions WHERE user_id=? AND active=TRUE", actor.ID); n != 1 {
		t.Fatal("fact not applied")
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE event_type IN ('reaction.changed','behavior.recorded')"); n != 2 {
		t.Fatalf("derived duplicate %d", n)
	}
}

// The consumer commits but the dispatcher loses its SQL acknowledgement.
// Drive real claims and both handlers without relying on broker timing.
func TestIntegrationReactionRedeliveryAfterLostOutboxAck(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, actor, video := fixtureUsersVideo(t, s)
	command, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "lost-ack")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(command)); err != nil {
		t.Fatal(err)
	}
	worker := feed.NewProcessor(s, nil, feed.Config{})
	consumer := feed.NewBehaviorProcessor(s, nil)
	for _, target := range []string{"rabbit", "kafka"} {
		first, err := s.ClaimOutboxTarget(ctx, "original", target, 10, domain.NowMS()+60000)
		if err != nil || len(first) == 0 {
			t.Fatalf("%s claim: %v %v", target, first, err)
		}
		handle := worker.Handle
		if target == "kafka" {
			handle = consumer.Handle
		}
		for _, event := range first {
			if err := handle(ctx, event); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.db.ExecContext(ctx, "UPDATE outbox SET lease_until=0 WHERE lease_owner='original' AND target=?", target); err != nil {
			t.Fatal(err)
		}
		retry, err := s.ClaimOutboxTarget(ctx, "replacement", target, 10, domain.NowMS()+60000)
		if err != nil || len(retry) != len(first) {
			t.Fatalf("%s reclaim: %v %v", target, retry, err)
		}
		for i, event := range retry {
			if event.ID != first[i].ID || !errors.Is(s.AckOutbox(ctx, event.ID, "original"), domain.ErrConflict) {
				t.Fatal("redelivery identity or lease fencing failed", event.ID)
			}
			if err := handle(ctx, event); err != nil {
				t.Fatal(err)
			}
			if err := s.AckOutbox(ctx, event.ID, "replacement"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE delivered_at IS NULL") != 0 ||
		rowsCount(t, s, "SELECT likes FROM video_counts WHERE video_id=?", video.ID) != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM notifications WHERE user_id=? AND kind='like'", author.ID) != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM behavior_events WHERE video_id=?", video.ID) != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM heat_buckets WHERE video_id=? AND score=3", video.ID) != 1 ||
		rowsCount(t, s, "SELECT version FROM heat_projection WHERE singleton=1") != 1 {
		t.Fatal("reclaimed effects did not converge to one like, notification and heat contribution")
	}
}

func TestIntegrationReactionCommandsReverseDeliveryAndDeletion(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, video := fixtureUsersVideo(t, s)
	first, err := s.AcceptReaction(ctx, "favorite", actor.ID, video.ID, true, "first")
	if err != nil {
		t.Fatal(err)
	}
	last, err := s.AcceptReaction(ctx, "favorite", actor.ID, video.ID, false, "last")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(last)); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(first)); err != nil {
		t.Fatal(err)
	}
	old, _ := s.ReactionCommand(ctx, actor.ID, first.ID)
	if old.Status != "superseded" {
		t.Fatal(old)
	}
	own, _ := s.Reactions(ctx, actor.ID, []int64{video.ID})
	if own[video.ID].Favorited {
		t.Fatal("late old event restored favorite")
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE event_type='reaction.changed'"); n != 0 {
		t.Fatal("coalesced no-op emitted effects")
	}
	pending, err := s.AcceptReaction(ctx, "favorite", actor.ID, video.ID, true, "pending")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListVideos(ctx, domain.VideoQuery{ViewerID: actor.ID, Favorites: true, Limit: 10})
	if err != nil || len(rows) != 1 {
		t.Fatalf("favorite overlay %v %v", rows, err)
	}
	forged := commandEvent(pending)
	forged.Data.ActorID++
	if err = s.ApplyReactionCommand(ctx, forged); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("forgery %v", err)
	}
	if err = s.DeleteVideo(ctx, video.ID, author.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(pending)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ReactionCommand(ctx, actor.ID, pending.ID)
	if got.Status != "rejected" {
		t.Fatal(got)
	}
	retried, err := s.AcceptReaction(ctx, "favorite", actor.ID, video.ID, true, "pending")
	if err != nil || retried.ID != pending.ID || retried.Status != "rejected" {
		t.Fatalf("retry after delete %+v %v", retried, err)
	}
	if _, err = s.AcceptReaction(ctx, "favorite", actor.ID, video.ID, false, "pending"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("changed payload after delete %v", err)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM reactions WHERE active=TRUE"); n != 0 {
		t.Fatal("deleted video was reacted to")
	}
}

func TestIntegrationReactionCommandVersionsAndRejectedIntent(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, video := fixtureUsersVideo(t, s)
	var wg sync.WaitGroup
	results := make(chan domain.ReactionCommand, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, i%2 == 0, "version-"+strconv.Itoa(i))
			results <- c
			errs <- err
		}(i)
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	seen := map[int64]bool{}
	var latest domain.ReactionCommand
	all := []domain.ReactionCommand{}
	for c := range results {
		if seen[c.Version] || c.Version < 1 || c.Version > 8 {
			t.Fatalf("duplicate/invalid version %+v", c)
		}
		seen[c.Version] = true
		if c.Version > latest.Version {
			latest = c
		}
		all = append(all, c)
	}
	if len(seen) != 8 {
		t.Fatal(seen)
	}
	if err := s.ApplyReactionCommand(ctx, commandEvent(latest)); err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		if err := s.ApplyReactionCommand(ctx, commandEvent(c)); err != nil {
			t.Fatal(err)
		}
	}
	own, err := s.Reactions(ctx, actor.ID, []int64{video.ID})
	if err != nil || own[video.ID].Liked != latest.Active {
		t.Fatalf("final intent %+v %v", own, err)
	}
	// Establish a true fact, then reject its pending cancellation after deletion.
	on, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "on")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(on)); err != nil {
		t.Fatal(err)
	}
	off, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, false, "off")
	if err != nil {
		t.Fatal(err)
	}
	own, err = s.Reactions(ctx, actor.ID, []int64{video.ID})
	if err != nil || own[video.ID].Liked {
		t.Fatalf("pending cancellation not reflected %+v %v", own, err)
	}
	if err = s.DeleteVideo(ctx, video.ID, author.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(off)); err != nil {
		t.Fatal(err)
	}
	own, err = s.Reactions(ctx, actor.ID, []int64{video.ID})
	if err != nil || !own[video.ID].Liked {
		t.Fatalf("rejected intent overrides fact %+v %v", own, err)
	}
}

func commandEvent(c domain.ReactionCommand) domain.Event {
	return domain.Event{ID: c.ID, Type: "reaction.requested", Target: "rabbit", OccurredAt: c.RequestedAt, Data: domain.EventData{ActorID: c.UserID, VideoID: c.VideoID, Kind: c.Kind, Active: c.Active}}
}

func TestIntegrationReactionCommandRollsBackFactWhenEffectsConflict(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, actor, video := fixtureUsersVideo(t, s)
	c, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "atomic-effects")
	if err != nil {
		t.Fatal(err)
	}
	conflict := domain.Event{ID: "effect:" + c.ID, Type: "test.conflict", Target: "rabbit", OccurredAt: c.RequestedAt}
	if err = s.Enqueue(ctx, []domain.Event{conflict}); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(c)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflict %v", err)
	}
	got, _ := s.ReactionCommand(ctx, actor.ID, c.ID)
	if got.Status != "pending" || got.CompletedAt != 0 {
		t.Fatalf("non-atomic status %+v", got)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM reactions WHERE user_id=?", actor.ID); n != 0 {
		t.Fatal("fact committed without effects")
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE event_type='behavior.recorded'"); n != 0 {
		t.Fatal("partial effects committed")
	}
}

func TestIntegrationReactionCommandsConcurrentRetryAndFactTransitions(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, actor, video := fixtureUsersVideo(t, s)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, true, "concurrent")
			if err == nil && c.Version != 1 {
				err = domain.ErrConflict
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	c, _ := s.ReactionCommand(ctx, actor.ID, "reaction:"+strconv.FormatInt(actor.ID, 10)+":concurrent")
	if err := s.ApplyReactionCommand(ctx, commandEvent(c)); err != nil {
		t.Fatal(err)
	}
	cancel, err := s.AcceptReaction(ctx, "like", actor.ID, video.ID, false, "cancel")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(cancel)); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyReactionCommand(ctx, commandEvent(c)); err != nil {
		t.Fatal(err)
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM reactions WHERE active=TRUE"); n != 0 {
		t.Fatal("cancel not materialized")
	}
	if n := rowsCount(t, s, "SELECT COUNT(*) FROM outbox WHERE event_type='reaction.changed'"); n != 2 {
		t.Fatalf("expected +1 and -1 exactly once: %d", n)
	}
}
