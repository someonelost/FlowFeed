package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"flowfeed/internal/domain"
)

type accountStub struct {
	*stubRepo
	change func(context.Context, int64, string, string) error
	save   func(context.Context, domain.Session, string) error
	list   func(context.Context, int64, int64) ([]domain.Session, error)
	revoke func(context.Context, int64, string) error
}

func (r *accountStub) ChangePasswordAndRevoke(c context.Context, a int64, o, n string) error {
	return r.change(c, a, o, n)
}
func (r *accountStub) SaveSessionIfPassword(c context.Context, s domain.Session, h string) error {
	return r.save(c, s, h)
}
func (r *accountStub) AccountSessions(c context.Context, a, n int64) ([]domain.Session, error) {
	return r.list(c, a, n)
}
func (r *accountStub) RevokeAccountSessions(c context.Context, a int64, k string) error {
	return r.revoke(c, a, k)
}

func TestAccountPasswordVerifiesOldSecretBeforeAtomicChange(t *testing.T) {
	hash, err := hashPassword("old correct password", 100000)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := &accountStub{stubRepo: &stubRepo{user: func(context.Context, int64) (domain.User, error) { return domain.User{ID: 7, PasswordHash: hash}, nil }}, change: func(_ context.Context, actor int64, expected, replacement string) error {
		calls++
		if actor != 7 || expected != hash || !verifyPassword(replacement, "new correct password") || verifyPassword(replacement, "old correct password") {
			t.Fatal("incorrect credential transition")
		}
		return nil
	}}
	s := testService(r)
	if err := s.ChangePassword(context.Background(), 7, "wrong password", "new correct password"); !errors.Is(err, domain.ErrCurrentPassword) {
		t.Fatal(err)
	}
	if err := s.ChangePassword(context.Background(), 7, "old correct password", "old correct password"); !errors.Is(err, domain.ErrPasswordUnchanged) {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("invalid request reached credential mutation")
	}
	if err := s.ChangePassword(context.Background(), 7, "old correct password", "new correct password"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestAccountLoginUsesPasswordGuardedSessionCreation(t *testing.T) {
	hash, err := hashPassword("correct password", 100000)
	if err != nil {
		t.Fatal(err)
	}
	r := &accountStub{stubRepo: &stubRepo{byName: func(context.Context, string) (domain.User, error) {
		return domain.User{ID: 7, Username: "someone", PasswordHash: hash}, nil
	}}, save: func(_ context.Context, s domain.Session, expected string) error {
		if s.UserID != 7 || expected != hash || len(s.TokenHash) != 64 {
			t.Fatal("lost password expectation")
		}
		return domain.ErrUnauthorized
	}}
	if _, _, err := testService(r).Login(context.Background(), "someone", "correct password"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("stale credential login succeeded: %v", err)
	}
}

func TestAccountSessionViewsDoNotExposeCredentials(t *testing.T) {
	code := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	digest := tokenHash(code)
	other := strings.Repeat("a", 64)
	r := &accountStub{stubRepo: &stubRepo{}, list: func(_ context.Context, a, now int64) ([]domain.Session, error) {
		if a != 7 || now != testNow.UnixMilli() {
			t.Fatal("invalid list scope")
		}
		return []domain.Session{{TokenHash: digest, UserID: 7, ExpiresAt: now + 1000}, {TokenHash: other, UserID: 7, ExpiresAt: now + 2000}}, nil
	}}
	items, err := testService(r).AccountSessions(context.Background(), 7, code)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || !items[0].Current || items[1].Current {
		t.Fatalf("bad views %#v", items)
	}
	raw, _ := json.Marshal(items)
	if strings.Contains(string(raw), digest) || strings.Contains(string(raw), code) || strings.Contains(string(raw), other) {
		t.Fatal("credential material exposed")
	}
	var kept string
	r.revoke = func(_ context.Context, a int64, k string) error {
		if a != 7 {
			t.Fatal(a)
		}
		kept = k
		return nil
	}
	if err := testService(r).RevokeAccountSessions(context.Background(), 7, code, true); err != nil || kept != digest {
		t.Fatalf("%s %v", kept, err)
	}
	if err := testService(r).RevokeAccountSessions(context.Background(), 7, code, false); err != nil || kept != "" {
		t.Fatalf("%s %v", kept, err)
	}
}
