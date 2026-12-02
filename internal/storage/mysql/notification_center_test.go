package mysql

import (
	"context"
	"testing"

	"flowfeed/internal/domain"
)

func TestIntegrationNotificationCenterFenceAndOwnership(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	owner, actor, _ := fixtureUsersVideo(t, s)
	insert := func(user int64, at int64) int64 {
		t.Helper()
		r, err := s.db.Exec(`INSERT INTO notifications (user_id,actor_id,kind,created_at) VALUES (?,?,?,?)`, user, actor.ID, "follow", at)
		if err != nil {
			t.Fatal(err)
		}
		id, err := r.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := insert(owner.ID, 1), insert(owner.ID, 1)
	other := insert(actor.ID, 1)
	summary, err := s.NotificationSummary(ctx, owner.ID)
	if err != nil || summary.UnreadCount != 2 || summary.ThroughID != second {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	page, err := s.NotificationEntries(ctx, owner.ID, 0, 1)
	if err != nil || len(page) != 1 || page[0].ID != second || page[0].Actor.ID != actor.ID || page[0].Actor.DisplayName != actor.DisplayName {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	next, err := s.NotificationEntries(ctx, owner.ID, second, 5)
	if err != nil || len(next) != 1 || next[0].ID != first {
		t.Fatalf("next=%+v err=%v", next, err)
	}
	// A later notification must remain unread after the visible snapshot's fence.
	later := insert(owner.ID, 2)
	if err := s.ReadNotificationsThrough(ctx, owner.ID, summary.ThroughID); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkNotificationsRead(ctx, owner.ID, []int64{other}); err != nil {
		t.Fatal(err)
	}
	summary, err = s.NotificationSummary(ctx, owner.ID)
	if err != nil || summary.UnreadCount != 1 || summary.ThroughID != later {
		t.Fatalf("after fence=%+v err=%v", summary, err)
	}
	otherSummary, err := s.NotificationSummary(ctx, actor.ID)
	if err != nil || otherSummary.UnreadCount != 1 {
		t.Fatalf("other owner modified: %+v %v", otherSummary, err)
	}
	if _, err := s.NotificationEntries(ctx, owner.ID, 0, 52); err != domain.ErrInvalid {
		t.Fatalf("unbounded page: %v", err)
	}
}
