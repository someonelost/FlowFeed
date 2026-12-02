package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"flowfeed/internal/core"
	"flowfeed/internal/domain"
)

type accountHTTPRepo struct{ *httpRepository }

func (r *accountHTTPRepo) SaveSessionIfPassword(c context.Context, s domain.Session, expected string) error {
	if r.users[s.UserID].PasswordHash != expected {
		return domain.ErrUnauthorized
	}
	return r.SaveSession(c, s)
}
func (r *accountHTTPRepo) ChangePasswordAndRevoke(_ context.Context, a int64, expected, replacement string) error {
	u := r.users[a]
	if u.PasswordHash != expected {
		return domain.ErrUnauthorized
	}
	u.PasswordHash = replacement
	r.users[a] = u
	return r.RevokeAccountSessions(context.Background(), a, "")
}
func (r *accountHTTPRepo) AccountSessions(_ context.Context, a, n int64) ([]domain.Session, error) {
	items := []domain.Session{}
	for _, s := range r.sessions {
		if s.UserID == a && s.ExpiresAt > n {
			items = append(items, s)
		}
	}
	return items, nil
}
func (r *accountHTTPRepo) RevokeAccountSessions(_ context.Context, a int64, keep string) error {
	for k, s := range r.sessions {
		if s.UserID == a && k != keep {
			delete(r.sessions, k)
		}
	}
	return nil
}

func accountServer(t *testing.T) (http.Handler, *core.Service, *accountHTTPRepo, string, string) {
	t.Helper()
	r := &accountHTTPRepo{&httpRepository{users: map[int64]domain.User{}, sessions: map[string]domain.Session{}, videos: map[int64]domain.Video{}}}
	c := core.New(r, core.Config{PasswordIterations: 100000})
	ctx := context.Background()
	if _, err := c.Register(ctx, "account_owner", "old correct password", "Owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Register(ctx, "other_owner", "other secret password", "Other"); err != nil {
		t.Fatal(err)
	}
	a, _, err := c.Login(ctx, "account_owner", "old correct password")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := c.Login(ctx, "other_owner", "other secret password")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Repo: r, Core: c, Media: &httpMedia{}, SecureCookie: true}
	return s.Handler(), c, r, a, b
}

func TestAccountHTTPPasswordChangeRevokesAllOwnSessions(t *testing.T) {
	h, c, _, own, other := accountServer(t)
	second, _, err := c.Login(context.Background(), "account_owner", "old correct password")
	if err != nil {
		t.Fatal(err)
	}
	w := request(h, "POST", "/api/v1/me/password", `{"old_password":"wrong password","new_password":"new correct password"}`, own, "", false)
	assertLocalized(t, w, 400, "current_password_invalid", "当前密码不正确，请重新输入。")
	if _, err := c.Authenticate(context.Background(), own); err != nil {
		t.Fatal("wrong old password logged current user out")
	}
	w = request(h, "POST", "/api/v1/me/password", `{"old_password":"old correct password","new_password":"new correct password"}`, own, "", false)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") || !strings.Contains(w.Header().Get("Set-Cookie"), "HttpOnly") {
		t.Fatal("session cookie not safely cleared")
	}
	for _, token := range []string{own, second} {
		assertErrorCode(t, request(h, "GET", "/api/v1/me", "", token, "", false), 401, "unauthorized")
	}
	if got := request(h, "GET", "/api/v1/me", "", other, "", false); got.Code != 200 {
		t.Fatal("other account session was revoked")
	}
	if _, _, err := c.Login(context.Background(), "account_owner", "new correct password"); err != nil {
		t.Fatal("replacement password does not authenticate")
	}
}

func TestAccountHTTPSessionIsolationAndRevokeControls(t *testing.T) {
	h, c, r, own, other := accountServer(t)
	second, _, err := c.Login(context.Background(), "account_owner", "old correct password")
	if err != nil {
		t.Fatal(err)
	}
	w := request(h, "GET", "/api/v1/me/sessions", "", own, "", false)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for hash := range r.sessions {
		if strings.Contains(w.Body.String(), hash) {
			t.Fatal("full token digest in session view")
		}
	}
	if strings.Contains(w.Body.String(), own) || strings.Contains(w.Body.String(), other) {
		t.Fatal("bearer token exposed")
	}
	w = request(h, "POST", "/api/v1/me/sessions/revoke-others", "", own, "", true)
	assertErrorCode(t, w, 403, "forbidden")
	w = request(h, "POST", "/api/v1/me/sessions/revoke-others", "", own, "", false)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if _, err := c.Authenticate(context.Background(), second); err == nil {
		t.Fatal("other own session survived")
	}
	for _, token := range []string{own, other} {
		if _, err := c.Authenticate(context.Background(), token); err != nil {
			t.Fatal("wrong session revoked")
		}
	}
	w = request(h, "POST", "/api/v1/me/sessions/revoke-all", "", own, "", false)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	assertErrorCode(t, request(h, "GET", "/api/v1/me/sessions", "", own, "", false), 401, "unauthorized")
	for _, path := range []string{"/api/v1/me/password", "/api/v1/me/sessions/revoke-all", "/api/v1/me/sessions/revoke-others"} {
		assertErrorCode(t, request(h, "POST", path, `{}`, "", "", false), 401, "unauthorized")
	}
}
