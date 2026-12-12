package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"flowfeed/internal/core"
	"flowfeed/internal/domain"
	"flowfeed/internal/feed"
)

type failedSessions struct{ domain.Repository }

func (failedSessions) Session(context.Context, string) (domain.Session, error) {
	return domain.Session{}, errors.New("temporary session storage outage")
}

func TestSessionFailureIsNotLogoutAndRevokedCookieCanBrowse(t *testing.T) {
	s, h, repo, token := testServer(t)
	s.Core = core.New(failedSessions{repo}, core.Config{})
	for _, path := range []string{"/api/v1/me", "/api/v1/feed?mode=following", "/api/v1/videos/42/card"} {
		got := request(h, "GET", path, "", token, "", true)
		if got.Code != 500 || got.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s: %d %s", path, got.Code, got.Body)
		}
	}
	s.Core = core.New(repo, core.Config{Now: func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }})
	s.Feed = feed.New(&detailRepository{httpRepository: repo}, nil, feed.Config{})
	key := sha256.Sum256([]byte(token))
	delete(repo.sessions, hex.EncodeToString(key[:]))
	for _, path := range []string{"/api/v1/me", "/api/v1/feed?mode=following"} {
		assertErrorCode(t, request(h, "GET", path, "", token, "", true), 401, "unauthorized")
	}
	got := request(h, "GET", "/api/v1/videos/42/card", "", token, "", true)
	if got.Code != 200 || got.Header().Get("Set-Cookie") != "" {
		t.Fatalf("public card with revoked cookie: %d %s", got.Code, got.Body)
	}
	assertErrorCode(t, request(h, "GET", "/api/v1/videos/42/card", "", token, "", false), 401, "unauthorized")
	got = request(h, "POST", "/api/v1/auth/logout", "", token, "http://example.com", true)
	if got.Code != 200 || !strings.Contains(got.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("explicit logout should clear stale cookie: %d %v", got.Code, got.Header())
	}
}

func TestSameOriginBehindTLSTerminatingProxy(t *testing.T) {
	s, h, _, token := testServer(t)
	backend := httptest.NewServer(h)
	defer backend.Close()
	upstream, _ := url.Parse(backend.URL)
	frontend := httptest.NewUnstartedServer(httputil.NewSingleHostReverseProxy(upstream))
	s.PublicOrigin = "https://" + frontend.Listener.Addr().String()
	frontend.StartTLS()
	defer frontend.Close()
	for _, c := range []struct {
		origin, forwarded string
		status            int
	}{{frontend.URL, "http", 200}, {"https://outside.invalid", "https", 403}, {backend.URL, "https", 403}} {
		r, err := http.NewRequest("POST", frontend.URL+"/api/v1/auth/logout", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", c.origin)
		r.Header.Set("X-Forwarded-Proto", c.forwarded)
		r.AddCookie(&http.Cookie{Name: "flowfeed_session", Value: token})
		res, err := frontend.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != c.status {
			t.Fatalf("origin=%s: %d want %d", c.origin, res.StatusCode, c.status)
		}
	}
}

func TestWriteRateLimitByAccountAndExistingKeyAtCapacity(t *testing.T) {
	s, _, _, _ := testServer(t)
	now := time.Now()
	for i := 0; i < 9998; i++ {
		s.limits[fmt.Sprint(i)] = bucket{at: now}
	}
	a := httptest.NewRequest("POST", "http://example.com", nil)
	b := a.WithContext(context.WithValue(a.Context(), authKey{}, principal{user: domain.User{ID: 2}}))
	a = a.WithContext(context.WithValue(a.Context(), authKey{}, principal{user: domain.User{ID: 1}}))
	if !s.allow(a, "write", 0, 2) || !s.allow(b, "write", 0, 1) || !s.allow(a, "write", 0, 2) {
		t.Fatal("full table or shared IP denied an existing account")
	}
	if s.allow(a, "write", 0, 2) || s.allow(b, "another-route", 0, 1) {
		t.Fatal("capacity or per-account limits were not enforced")
	}
}

func TestFeedRejectsUnrecognizedMode(t *testing.T) {
	s, h, repo, _ := testServer(t)
	s.Feed = nil
	for _, mode := range []string{"", "unknown", "discover&mode=following"} {
		assertErrorCode(t, request(h, "GET", "/api/v1/feed?mode="+mode, "", "", "", false), 400, "invalid_input")
	}
	s.Core = core.New(failedSessions{repo}, core.Config{})
	for _, query := range []string{"", "?mode=discover", "?mode=following"} {
		// Invalid explicit authentication proves we got past mode validation.
		assertErrorCode(t, request(h, "GET", "/api/v1/feed"+query, "", "expired", "", false), 401, "unauthorized")
	}
}

func TestMediaPauseRejectsNewSessionsButAllowsReading(t *testing.T) {
	_, h, repo, token := resumableHTTP(t)
	u := createResumable(t, h, token)
	mediaWritesDegraded.Store(true)
	t.Cleanup(func() { mediaWritesDegraded.Store(false) })
	assertErrorCode(t, request(h, "POST", "/api/v1/uploads", "{}", token, "", false), 503, "media_unavailable")
	if len(repo.items) != 1 {
		t.Fatal("created a reservation while media writes were paused")
	}
	got := request(h, "GET", "/api/v1/uploads/"+u.ID, "", token, "", false)
	if got.Code != 200 {
		t.Fatalf("existing upload unavailable: %d", got.Code)
	}
}
