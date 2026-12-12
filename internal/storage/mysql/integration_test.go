package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/platform"
	driver "github.com/go-sql-driver/mysql"
)

// FLOWFEED_TEST_DSN must point to an existing dedicated database whose name
// contains "test". These tests delete every FlowFeed table row in that database.
func integrationStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("FLOWFEED_TEST_DSN")
	if dsn == "" {
		t.Skip("set FLOWFEED_TEST_DSN for real MySQL integration; no database was contacted")
	}
	cfg, err := driver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(cfg.DBName), "test") {
		t.Fatal("refusing non-test database: name must contain 'test'")
	}
	cfg.MultiStatements = false
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(12)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err = db.PingContext(ctx); err != nil {
		t.Fatalf("test MySQL unavailable: %v", err)
	}
	// Use the same version/checksum/locking contract as deployment. Replaying
	// raw DDL per test is not safe once migrations include CREATE INDEX or ALTER.
	if err := platform.Migrate(ctx, db); err != nil {
		t.Fatalf("test schema migration: %v", err)
	}
	for _, table := range []string{"outbox_recoveries", "upload_parts", "upload_sessions", "media_assets", "media_usage", "realtime_events", "realtime_heads", "direct_messages", "publish_requests", "consumer_inbox", "outbox", "reaction_commands", "reaction_intents", "behavior_events", "behavior_requests", "behavior_contribution_windows", "heat_buckets", "notifications", "feed_inbox", "comments", "reactions", "follows", "author_delivery", "video_counts", "videos", "sessions", "users"} {
		if _, err = db.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.ExecContext(ctx, `UPDATE media_budget SET used_bytes=0,object_count=0 WHERE singleton=1`); err != nil {
		t.Fatal(err)
	}
	if rowsCount(t, New(db), `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='heat_projection'`) > 0 {
		if _, err = db.ExecContext(ctx, `UPDATE heat_projection SET version=0 WHERE singleton=1`); err != nil {
			t.Fatal(err)
		}
	}
	return New(db)
}
func fixtureUsersVideo(t *testing.T, s *Store) (domain.User, domain.User, domain.Video) {
	t.Helper()
	ctx := context.Background()
	u, err := s.CreateUser(ctx, domain.User{Username: "author", DisplayName: "Author", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateUser(ctx, domain.User{Username: "viewer", DisplayName: "Viewer", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	fixtureMedia(t, s, u.ID, fmt.Sprintf("/media/%d/x.mp4", u.ID))
	v, err := s.CreateVideo(ctx, domain.Video{AuthorID: u.ID, Title: "sample", MediaPath: fmt.Sprintf("/media/%d/x.mp4", u.ID), PublishedAt: domain.NowMS(), CreatedAt: domain.NowMS()})
	if err != nil {
		t.Fatal(err)
	}
	return u, a, v
}
func fixtureMedia(t *testing.T, s *Store, owner int64, path string) {
	t.Helper()
	if err := s.AdoptMedia(context.Background(), domain.MediaAsset{Path: path, UserID: owner, Size: 24, CreatedAt: domain.NowMS()}, false); err != nil {
		t.Fatal(err)
	}
}

func rowsCount(t *testing.T, s *Store, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegrationCardFollowingWithoutVideoReaction(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, viewer, v := fixtureUsersVideo(t, s)
	path := fmt.Sprintf("/media/%d/self.mp4", viewer.ID)
	fixtureMedia(t, s, viewer.ID, path)
	own, err := s.CreateVideo(ctx, domain.Video{AuthorID: viewer.ID, Title: "self", MediaPath: path, PublishedAt: domain.NowMS(), CreatedAt: domain.NowMS()})
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{true, false} {
		if _, err := s.SetFollow(ctx, viewer.ID, author.ID, active); err != nil {
			t.Fatal(err)
		}
		got, err := s.Reactions(ctx, viewer.ID, []int64{v.ID, own.ID})
		if err != nil || got[v.ID] != (domain.Reaction{Following: active}) || got[own.ID].Following {
			t.Fatalf("follow=%t: reactions=%+v err=%v", active, got, err)
		}
	}
}

func TestIntegrationTransitionsAreAtomicAndIdempotent(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, v := fixtureUsersVideo(t, s)
	if changed, err := s.SetFollow(ctx, actor.ID, author.ID, true); err != nil || !changed {
		t.Fatalf("follow %v %v", changed, err)
	}
	if changed, err := s.SetFollow(ctx, actor.ID, author.ID, true); err != nil || changed {
		t.Fatalf("duplicate follow %v %v", changed, err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := s.SetReaction(ctx, "like", actor.ID, v.ID, true); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM reactions WHERE video_id=? AND active=TRUE`, v.ID); got != 1 {
		t.Fatalf("reaction rows %d", got)
	}
	// publish + follow + reaction task + reaction behavior = four outbox records.
	if n := rowsCount(t, s, `SELECT COUNT(*) FROM outbox`); n != 4 {
		t.Fatalf("outbox rows %d", n)
	}
	if err := s.AppendInbox(ctx, []domain.InboxItem{{UserID: actor.ID, VideoID: v.ID}, {UserID: actor.ID, VideoID: v.ID}}); err != nil {
		t.Fatal(err)
	}
	items, err := s.Inbox(ctx, actor.ID, domain.Cursor{}, 20)
	if err != nil || len(items) != 1 {
		t.Fatalf("inbox %#v %v", items, err)
	}
	if _, err = s.SetFollow(ctx, actor.ID, author.ID, false); err != nil {
		t.Fatal(err)
	}
	items, err = s.Inbox(ctx, actor.ID, domain.Cursor{}, 20)
	if err != nil || len(items) != 0 {
		t.Fatalf("unfollow leaked %#v %v", items, err)
	}
	if err = s.DeleteVideo(ctx, v.ID, actor.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("delete ownership %v", err)
	}
}

func TestIntegrationRoutingPromotesAndRemainsSticky(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, _ := fixtureUsersVideo(t, s)
	if ids, err := s.PullAuthorIDs(ctx, nil, 1); err != nil || len(ids) != 0 {
		t.Fatalf("empty routing: %v %v", ids, err)
	}
	if _, err := s.SetFollow(ctx, actor.ID, author.ID, true); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.PullAuthorIDs(ctx, []int64{actor.ID, author.ID}, 2); err != nil || len(ids) != 0 {
		t.Fatalf("small author became pull: %v %v", ids, err)
	}
	if ids, err := s.PullAuthorIDs(ctx, []int64{actor.ID, author.ID}, 1); err != nil || len(ids) != 1 || ids[0] != author.ID {
		t.Fatalf("threshold author missing: %v %v", ids, err)
	}
	if err := s.MarkPullAuthor(ctx, author.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkPullAuthor(ctx, author.ID); err != nil {
		t.Fatal("idempotent mark", err)
	}
	if _, err := s.SetFollow(ctx, actor.ID, author.ID, false); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.PullAuthorIDs(ctx, []int64{author.ID}, 2); err != nil || len(ids) != 1 || ids[0] != author.ID {
		t.Fatalf("demoted author lost sticky routing: %v %v", ids, err)
	}
	if ids, err := s.PullAuthorIDs(ctx, []int64{actor.ID}, 1); err != nil || len(ids) != 0 {
		t.Fatalf("nonrequested sticky author leaked: %v %v", ids, err)
	}
	if err := s.MarkPullAuthor(ctx, -1); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("invalid mark accepted: %v", err)
	}
}

func TestIntegrationDeleteUsesResourceFirstAndChecksOwner(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, v := fixtureUsersVideo(t, s)
	c, err := s.CreateComment(ctx, domain.Comment{VideoID: v.ID, AuthorID: actor.ID, Body: "a comment"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteComment(ctx, c.ID, author.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("comment ownership: %v", err)
	}
	if err = s.DeleteComment(ctx, c.ID, actor.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteComment(ctx, c.ID, actor.ID); err != nil {
		t.Fatal("idempotent comment delete", err)
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM outbox WHERE event_type='comment.deleted'`); got != 1 {
		t.Fatalf("duplicate delete task: %d", got)
	}
	if err = s.DeleteVideo(ctx, v.ID, actor.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("video ownership: %v", err)
	}
	if err = s.DeleteVideo(ctx, v.ID, author.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Video(ctx, v.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleted video still readable: %v", err)
	}
	if err = s.DeleteVideo(ctx, v.ID, author.ID); err != nil {
		t.Fatal("idempotent video delete", err)
	}
}

func TestIntegrationConsumerDedupAndSignedCounterConverge(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, v := fixtureUsersVideo(t, s)
	now := domain.NowMS()
	minus := domain.Event{ID: "minus", Type: "reaction.changed", Data: domain.EventData{VideoID: v.ID, AuthorID: author.ID, ActorID: actor.ID, Kind: "like", Delta: -1}, OccurredAt: now}
	plus := minus
	plus.ID = "plus"
	plus.Data.Delta = 1
	plus.Data.Active = true
	for _, e := range []domain.Event{minus, minus, plus, plus} {
		if err := s.ApplyCounter(ctx, e); err != nil {
			t.Fatal(err)
		}
		if err := s.ApplyNotification(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := s.Counts(ctx, []int64{v.ID})
	if err != nil || counts[v.ID].Likes != 0 {
		t.Fatalf("counts %#v %v", counts, err)
	}
	if n := rowsCount(t, s, `SELECT COUNT(*) FROM notifications`); n != 1 {
		t.Fatalf("notifications %d", n)
	}
	behavior := domain.Event{ID: "behavior1", Type: "behavior.recorded", Data: domain.EventData{VideoID: v.ID, ActorID: actor.ID, Kind: "view", Delta: 1}, OccurredAt: now}
	if err = s.ApplyBehavior(ctx, behavior); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyBehavior(ctx, behavior); err != nil {
		t.Fatal(err)
	}
	scores, err := s.HotScores(ctx, now/60000*60000, (now/60000+1)*60000, 10)
	if err != nil || len(scores) != 1 || scores[0].Score != 1 {
		t.Fatalf("scores %#v %v", scores, err)
	}
	counts, err = s.Counts(ctx, []int64{v.ID})
	if err != nil || counts[v.ID].Views != 1 {
		t.Fatalf("views %#v %v", counts, err)
	}
}

func TestIntegrationOutboxLeaseAndBehaviorIdentity(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	_, actor, v := fixtureUsersVideo(t, s)
	claimed, err := s.ClaimOutbox(ctx, "worker1", 20, domain.NowMS()+60000)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim %#v %v", claimed, err)
	}
	other, err := s.ClaimOutbox(ctx, "worker2", 20, domain.NowMS()+60000)
	if err != nil || len(other) != 0 {
		t.Fatalf("double claim %#v %v", other, err)
	}
	if err = s.AckOutbox(ctx, claimed[0].ID, "worker2"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stolen ACK %v", err)
	}
	if err = s.AckOutbox(ctx, claimed[0].ID, "worker1"); err != nil {
		t.Fatal(err)
	}
	b := domain.Behavior{ID: "stable", VideoID: v.ID, ActorID: actor.ID, Kind: "view", OccurredAt: domain.NowMS()}
	if err = s.RecordBehavior(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordBehavior(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.Kind = "watch"
	b.Duration = 5000
	if err = s.RecordBehavior(ctx, b); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflicting duplicate %v", err)
	}
	if n := rowsCount(t, s, `SELECT COUNT(*) FROM outbox WHERE target='kafka'`); n != 1 {
		t.Fatalf("duplicate behavior outbox %d", n)
	}
}

func TestIntegrationOutboxFailureExpiresAndPreservesDiagnostics(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	fixtureUsersVideo(t, s)
	rows, err := s.ClaimOutbox(ctx, "old", 1, domain.NowMS()+60000)
	if err != nil || len(rows) != 1 {
		t.Fatalf("claim %#v %v", rows, err)
	}
	id := rows[0].ID
	if _, err = s.db.Exec(`UPDATE outbox SET lease_until=? WHERE id=?`, domain.NowMS()-1, id); err != nil {
		t.Fatal(err)
	}
	if err = s.AckOutbox(ctx, id, "old"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expired ACK %v", err)
	}
	rows, err = s.ClaimOutbox(ctx, "new", 1, domain.NowMS()+60000)
	if err != nil || len(rows) != 1 {
		t.Fatalf("reclaim %#v %v", rows, err)
	}
	if _, err = s.db.Exec(`UPDATE outbox SET attempts=11 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err = s.FailOutbox(ctx, id, "new", "terminal fixture", domain.NowMS()+1000); err != nil {
		t.Fatal(err)
	}
	var terminal bool
	var attempts int
	var diagnostic string
	if err = s.db.QueryRow(`SELECT terminal,attempts,last_error FROM outbox WHERE id=?`, id).Scan(&terminal, &attempts, &diagnostic); err != nil {
		t.Fatal(err)
	}
	if !terminal || attempts != 12 || diagnostic != "terminal fixture" {
		t.Fatalf("failure evidence %v %d %s", terminal, attempts, diagnostic)
	}
}

func TestIntegrationEnqueueRejectsConflictingImmutablePayload(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	at := domain.NowMS()
	event := domain.Event{ID: "continuation", Type: "video.published", Target: "rabbit", OccurredAt: at, Data: domain.EventData{VideoID: 1}}
	if err := s.Enqueue(ctx, []domain.Event{event, event}); err != nil {
		t.Fatal(err)
	}
	event.Attempts = 2
	if err := s.Enqueue(ctx, []domain.Event{event}); err != nil {
		t.Fatal(err)
	}
	event.Data.VideoID = 2
	if err := s.Enqueue(ctx, []domain.Event{event}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflict %v", err)
	}
	if n := rowsCount(t, s, `SELECT COUNT(*) FROM outbox`); n != 1 {
		t.Fatalf("outbox %d", n)
	}
}

func TestIntegrationCompositeCursorStableWithTiesAndDeletedRows(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, actor, first := fixtureUsersVideo(t, s)
	all := []domain.Video{first}
	for i := 0; i < 5; i++ {
		v, err := s.CreateVideo(ctx, domain.Video{AuthorID: author.ID, Title: fmt.Sprintf("video %d", i), MediaPath: fmt.Sprintf("/media/%d/x.mp4", author.ID), PublishedAt: first.PublishedAt, CreatedAt: first.CreatedAt})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, v)
	}
	if err := s.DeleteVideo(ctx, all[3].ID, author.ID); err != nil {
		t.Fatal(err)
	}
	before := domain.Cursor{}
	seen := map[int64]bool{}
	for {
		rows, err := s.ListVideos(ctx, domain.VideoQuery{AuthorID: author.ID, Before: before, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		for _, v := range rows {
			if seen[v.ID] || v.ID == all[3].ID {
				t.Fatalf("duplicate/deleted row: %#v", v)
			}
			if before.ID > 0 && v.PublishedAt == before.Time && v.ID >= before.ID {
				t.Fatalf("tuple cursor did not advance: %#v after %#v", v, before)
			}
			seen[v.ID] = true
			before = domain.Cursor{Time: v.PublishedAt, ID: v.ID}
		}
	}
	if len(seen) != 5 {
		t.Fatalf("pagination omitted rows: %#v", seen)
	}
	if _, err := s.SetReaction(ctx, "favorite", actor.ID, first.ID, true); err != nil {
		t.Fatal(err)
	}
	favorites, err := s.ListVideos(ctx, domain.VideoQuery{ViewerID: actor.ID, Favorites: true, Limit: 10})
	if err != nil || len(favorites) != 1 || favorites[0].ID != first.ID {
		t.Fatalf("favorite query: %#v %v", favorites, err)
	}
	if _, err = s.SetReaction(ctx, "favorite", actor.ID, first.ID, false); err != nil {
		t.Fatal(err)
	}
	favorites, err = s.ListVideos(ctx, domain.VideoQuery{ViewerID: actor.ID, Favorites: true, Limit: 10})
	if err != nil || len(favorites) != 0 {
		t.Fatalf("unfavorite stale result: %#v %v", favorites, err)
	}
}

func TestIntegrationRejectedMutationLeavesNoOutboxEffects(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	author, _, v := fixtureUsersVideo(t, s)
	before := rowsCount(t, s, `SELECT COUNT(*) FROM outbox`)
	if _, err := s.SetReaction(ctx, "like", author.ID+1000000, v.ID, true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing actor: %v", err)
	}
	if after := rowsCount(t, s, `SELECT COUNT(*) FROM outbox`); after != before {
		t.Fatalf("outbox escaped failed mutation: before=%d after=%d", before, after)
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM reactions`); got != 0 {
		t.Fatalf("failed mutation left reaction: %d", got)
	}
	if err := s.DeleteVideo(ctx, v.ID, author.ID); err != nil {
		t.Fatal(err)
	}
	before = rowsCount(t, s, `SELECT COUNT(*) FROM outbox`)
	if _, err := s.CreateComment(ctx, domain.Comment{VideoID: v.ID, AuthorID: author.ID, Body: "late"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("comment on deleted video: %v", err)
	}
	if after := rowsCount(t, s, `SELECT COUNT(*) FROM outbox`); after != before {
		t.Fatalf("deleted-video mutation emitted events: before=%d after=%d", before, after)
	}
}
