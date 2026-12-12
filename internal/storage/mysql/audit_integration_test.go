package mysql

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/media"
)

func TestIntegrationPublicationAndMediaCollectionSerialize(t *testing.T) {
	for _, idem := range []bool{false, true} {
		for _, collectionFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("idempotent=%t/collectionFirst=%t", idem, collectionFirst), func(t *testing.T) {
				s := integrationStore(t)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				author, err := s.CreateUser(ctx, domain.User{Username: "publisher", DisplayName: "Publisher", PasswordHash: "fixture"})
				if err != nil {
					t.Fatal(err)
				}
				root := t.TempDir()
				files, err := media.NewLocal(root)
				if err != nil {
					t.Fatal(err)
				}
				owner := fmt.Sprint(author.ID)
				if err = os.MkdirAll(filepath.Join(root, owner), 0700); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"clip.mp4", "cover.png"} {
					if err = os.WriteFile(filepath.Join(root, owner, name), []byte("fixture file"), 0600); err != nil {
						t.Fatal(err)
					}
					fixtureMedia(t, s, author.ID, "/media/"+owner+"/"+name)
				}
				v := domain.Video{AuthorID: author.ID, Title: "race fence", MediaPath: "/media/" + owner + "/clip.mp4", CoverPath: "/media/" + owner + "/cover.png"}
				publish := func() error {
					var e error
					if idem {
						_, e = s.CreateVideoOnce(ctx, v, "race-fence")
					} else {
						_, e = s.CreateVideo(ctx, v)
					}
					return e
				}
				collect := func(remove func() error) error {
					return s.CollectMedia(ctx, author.ID, v.CoverPath, domain.NowMS()+1, remove)
				}
				entered, release := make(chan struct{}), make(chan struct{})
				pubDone, colDone := make(chan error, 1), make(chan error, 1)
				if collectionFirst {
					s.SetPublicationFileCheck(files.Exists)
					go func() {
						colDone <- collect(func() error { close(entered); <-release; return files.RemoveMedia(author.ID, v.CoverPath) })
					}()
				} else {
					s.SetPublicationFileCheck(func(owner int64, p string) bool {
						if p == v.CoverPath {
							close(entered)
							<-release
						}
						return files.Exists(owner, p)
					})
					go func() { pubDone <- publish() }()
				}
				select {
				case <-entered:
				case <-ctx.Done():
					close(release)
					t.Fatal("operation never acquired media fence")
				}
				if collectionFirst {
					go func() { pubDone <- publish() }()
				} else {
					go func() { colDone <- collect(func() error { return files.RemoveMedia(author.ID, v.CoverPath) }) }()
				}
				close(release)
				pubErr, colErr := <-pubDone, <-colDone
				want := int64(1)
				if collectionFirst {
					want = 0
					if colErr != nil || !errors.Is(pubErr, domain.ErrNotFound) || files.Exists(author.ID, v.CoverPath) {
						t.Fatalf("collection first: publish=%v collect=%v", pubErr, colErr)
					}
				} else if pubErr != nil || !errors.Is(colErr, domain.ErrConflict) || !files.Exists(author.ID, v.MediaPath) || !files.Exists(author.ID, v.CoverPath) {
					t.Fatalf("publication first: publish=%v collect=%v", pubErr, colErr)
				}
				for _, table := range []string{"videos", "video_counts", "outbox"} {
					if got := rowsCount(t, s, "SELECT COUNT(*) FROM "+table); got != want {
						t.Fatalf("%s rows=%d want=%d", table, got, want)
					}
				}
				if idem && !collectionFirst {
					s.SetPublicationFileCheck(func(int64, string) bool { return false })
					if err := publish(); err != nil {
						t.Fatalf("existing receipt rechecked file: %v", err)
					}
				}
			})
		}
	}
}

func TestIntegrationOutboxTerminalRecoveryKeepsOriginalIdentity(t *testing.T) {
	s := integrationStore(t)
	ctx := t.Context()
	author, actor, v := fixtureUsersVideo(t, s)
	if _, err := s.db.ExecContext(ctx, `UPDATE outbox SET delivered_at=?`, domain.NowMS()); err != nil {
		t.Fatal(err)
	}
	command, err := s.AcceptReaction(ctx, "like", actor.ID, v.ID, true, "broker-down")
	if err != nil {
		t.Fatal(err)
	}
	claim := func() []domain.Event {
		rows, err := s.ClaimOutboxTarget(ctx, "dispatcher-rehearsal", "rabbit", 1, domain.NowMS()+30000)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	for i := range 12 {
		rows := claim()
		if len(rows) != 1 || rows[0].ID != command.ID || rows[0].Attempts != i {
			t.Fatalf("attempt %d: %+v", i, rows)
		}
		if err = s.FailOutbox(ctx, command.ID, "dispatcher-rehearsal", "broker unreachable", domain.NowMS()); err != nil {
			t.Fatal(err)
		}
	}
	if len(claim()) != 0 {
		t.Fatal("terminal event still eligible")
	}
	if _, e := s.RecoverOutbox(ctx, command.ID, "kafka", "", "", false); !errors.Is(e, domain.ErrNotFound) {
		t.Fatalf("wrong target: %v", e)
	}
	preview, err := s.RecoverOutbox(ctx, command.ID, "rabbit", "", "", false)
	if err != nil || preview.State != "eligible" || preview.Attempts != 12 || len(claim()) != 0 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	for _, want := range []string{"requeued", "already_requeued"} {
		r, e := s.RecoverOutbox(ctx, command.ID, "rabbit", "incident-1", "broker healthy", true)
		if e != nil || r.State != want {
			t.Fatalf("want %s: %+v %v", want, r, e)
		}
	}
	rows := claim()
	if len(rows) != 1 || rows[0].ID != command.ID || rows[0].Attempts != 0 {
		t.Fatal(rows)
	}
	for range 2 {
		if err = s.ApplyReactionCommand(ctx, rows[0]); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.AckOutbox(ctx, command.ID, "dispatcher-rehearsal"); err != nil {
		t.Fatal(err)
	}
	c, err := s.ReactionCommand(ctx, actor.ID, command.ID)
	if err != nil || c.Status != "applied" {
		t.Fatalf("command: %+v %v", c, err)
	}
	effect := claim()
	if len(effect) != 1 || effect[0].Type != "reaction.changed" {
		t.Fatal(effect)
	}
	for range 2 {
		if err = s.ApplyCounter(ctx, effect[0]); err != nil {
			t.Fatal(err)
		}
		if err = s.ApplyNotification(ctx, effect[0]); err != nil {
			t.Fatal(err)
		}
	}
	if rowsCount(t, s, "SELECT likes FROM video_counts WHERE video_id=?", v.ID) != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM notifications WHERE user_id=?", author.ID) != 1 ||
		rowsCount(t, s, "SELECT COUNT(*) FROM outbox_recoveries WHERE event_id=? AND prior_attempts=12", command.ID) != 1 {
		t.Fatal("replayed counters, notifications, or operator audit duplicated")
	}
}
