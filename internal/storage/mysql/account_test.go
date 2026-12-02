package mysql

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

func accountFixture(t *testing.T, s *Store, name, hash string) domain.User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), domain.User{Username: name, DisplayName: name, PasswordHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestIntegrationAccountPasswordRevocationRejectsStaleLogin(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	u := accountFixture(t, s, "account_owner", "old-hash")
	other := accountFixture(t, s, "account_other", "other-hash")
	expiry := time.Now().Add(time.Hour).UnixMilli()
	if err := s.SaveSessionIfPassword(ctx, domain.Session{UserID: other.ID, TokenHash: strings.Repeat("f", 64), ExpiresAt: expiry}, "other-hash"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errs := make(chan error, 12)
	var group sync.WaitGroup
	for n := 0; n < 12; n++ {
		group.Add(1)
		go func(n int) {
			defer group.Done()
			<-start
			errs <- s.SaveSessionIfPassword(ctx, domain.Session{UserID: u.ID, TokenHash: fmt.Sprintf("%064x", n+1), ExpiresAt: expiry}, "old-hash")
		}(n)
	}
	close(start)
	if err := s.ChangePasswordAndRevoke(ctx, u.ID, "old-hash", "new-hash"); err != nil {
		t.Fatal(err)
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatal(err)
		}
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, u.ID); got != 0 {
		t.Fatalf("%d stale sessions survived password change", got)
	}
	if err := s.SaveSessionIfPassword(ctx, domain.Session{UserID: u.ID, TokenHash: strings.Repeat("a", 64), ExpiresAt: expiry}, "old-hash"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("stale password accepted: %v", err)
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, other.ID); got != 1 {
		t.Fatal("other account was logged out")
	}
	if err := s.SaveSessionIfPassword(ctx, domain.Session{UserID: u.ID, TokenHash: strings.Repeat("a", 64), ExpiresAt: expiry}, "new-hash"); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationAccountSessionCapAndOwnerRevocation(t *testing.T) {
	s := integrationStore(t)
	ctx := context.Background()
	u := accountFixture(t, s, "account_owner", "hash")
	other := accountFixture(t, s, "account_other", "other")
	now := time.Now()
	keep := fmt.Sprintf("%064x", 25)
	for n := 1; n <= 25; n++ {
		if err := s.SaveSessionIfPassword(ctx, domain.Session{UserID: u.ID, TokenHash: fmt.Sprintf("%064x", n), ExpiresAt: now.Add(time.Hour + time.Duration(n)*time.Second).UnixMilli()}, "hash"); err != nil {
			t.Fatal(err)
		}
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, u.ID); got != 20 {
		t.Fatalf("session cap %d", got)
	}
	if err := s.SaveSessionIfPassword(ctx, domain.Session{UserID: other.ID, TokenHash: strings.Repeat("b", 64), ExpiresAt: now.Add(time.Hour).UnixMilli()}, "other"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAccountSessions(ctx, u.ID, keep); err != nil {
		t.Fatal(err)
	}
	rows, err := s.AccountSessions(ctx, u.ID, now.UnixMilli())
	if err != nil || len(rows) != 1 || rows[0].TokenHash != keep {
		t.Fatalf("%#v %v", rows, err)
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, other.ID); got != 1 {
		t.Fatal("other account session deleted")
	}
	if err := s.RevokeAccountSessions(ctx, u.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, u.ID); got != 0 {
		t.Fatal("revoke all failed")
	}
}
