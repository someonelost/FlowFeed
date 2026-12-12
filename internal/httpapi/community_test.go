package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"flowfeed/internal/core"
	"flowfeed/internal/domain"
)

type communityHTTPRepo struct {
	*httpRepository
	viewer int64
}

func (r *communityHTTPRepo) PublicProfile(_ context.Context, target, viewer int64) (domain.UserProfile, error) {
	r.viewer = viewer
	u, err := r.User(context.Background(), target)
	return domain.UserProfile{User: u, PublishedCount: 4, IsFollowing: viewer == 7}, err
}
func (r *communityHTTPRepo) UserConnections(_ context.Context, target, viewer int64, kind string, after int64, n int) ([]domain.UserConnection, error) {
	r.viewer = viewer
	return []domain.UserConnection{{User: domain.User{ID: 8, Username: "other", PasswordHash: "private-password"}, IsFollowing: viewer == 7}}, nil
}

func communityHTTP(t *testing.T) (http.Handler, *communityHTTPRepo, string) {
	t.Helper()
	s, _, base, token := testServer(t)
	repo := &communityHTTPRepo{httpRepository: base}
	s.Repo, s.Core = repo, core.New(repo, core.Config{Now: func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }})
	mux := http.NewServeMux()
	s.registerCommunityRoutes(mux)
	return mux, repo, token
}

func TestCommunityHTTPGuestAndAuthenticatedViews(t *testing.T) {
	h, repo, token := communityHTTP(t)
	for _, credential := range []string{"", token} {
		w := request(h, "GET", "/api/v1/users/8/profile", "", credential, "", false)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "password") {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
		var p domain.UserProfile
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.IsFollowing != (credential != "") || (repo.viewer > 0) != (credential != "") {
			t.Fatalf("viewer=%d profile=%+v", repo.viewer, p)
		}
	}
	w := request(h, "GET", "/api/v1/users/8/followers?limit=1", "", token, "", false)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-password") || !strings.Contains(w.Body.String(), `"is_following":true`) {
		t.Fatalf("connections status=%d body=%s", w.Code, w.Body)
	}
}

func TestCommunityHTTPInvalidCredentialsAndPagination(t *testing.T) {
	h, _, _ := communityHTTP(t)
	for _, path := range []string{"/api/v1/users/8/profile", "/api/v1/users/8/following", "/api/v1/users/8/followers"} {
		w := request(h, "GET", path, "", "expired", "", true)
		if w.Code != 200 || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("stale cookie must behave as guest without racing a fresh login: %d", w.Code)
		}
	}
	for _, query := range []string{"limit=0", "limit=51", "limit=2&limit=3", "cursor=0", "cursor=-1", "cursor=01", "cursor=", "other=1", "cursor=%zz"} {
		w := request(h, "GET", "/api/v1/users/8/followers?"+query, "", "", "", false)
		assertErrorCode(t, w, 400, "invalid_input")
	}
	w := request(h, "GET", "/api/v1/users/999/followers", "", "", "", false)
	assertErrorCode(t, w, 404, "not_found")
	for _, credential := range []string{"empty-cookie", "basic"} {
		r := httptest.NewRequest("GET", "http://example.com/api/v1/users/8/profile", nil)
		if credential == "empty-cookie" {
			r.AddCookie(&http.Cookie{Name: "flowfeed_session", Value: ""})
		} else {
			r.Header.Set("Authorization", "Basic invalid")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if credential == "empty-cookie" {
			if w.Code != 200 {
				t.Fatalf("empty cookie: %d", w.Code)
			}
			continue
		}
		assertErrorCode(t, w, 401, "unauthorized")
	}
}
