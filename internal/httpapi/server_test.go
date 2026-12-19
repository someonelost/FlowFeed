package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"strata/internal/core"
	"strata/internal/domain"
	"strata/internal/feed"
)

// The embedded interface intentionally panics if a test unexpectedly reaches a
// persistence operation it did not configure. This catches extra business work
// on unauthorized and invalid requests, without replacing the real core service.
type httpRepository struct {
	domain.Repository
	users          map[int64]domain.User
	sessions       map[string]domain.Session
	videos         map[int64]domain.Video
	deletedVideo   [2]int64
	deletedComment [2]int64
	created        int
	pingErr        error
}

func (r *httpRepository) Ping(context.Context) error { return r.pingErr }
func (r *httpRepository) CreateUser(_ context.Context, u domain.User) (domain.User, error) {
	for _, existing := range r.users {
		if existing.Username == u.Username {
			return domain.User{}, domain.ErrConflict
		}
	}
	r.created++
	u.ID = int64(len(r.users) + 1)
	r.users[u.ID] = u
	return u, nil
}
func (r *httpRepository) User(_ context.Context, id int64) (domain.User, error) {
	u, ok := r.users[id]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}
func (r *httpRepository) UserByName(_ context.Context, name string) (domain.User, error) {
	for _, u := range r.users {
		if u.Username == name {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}
func (r *httpRepository) SaveSession(_ context.Context, s domain.Session) error {
	r.sessions[s.TokenHash] = s
	return nil
}
func (r *httpRepository) Session(_ context.Context, hash string) (domain.Session, error) {
	s, ok := r.sessions[hash]
	if !ok {
		return domain.Session{}, domain.ErrNotFound
	}
	return s, nil
}
func (r *httpRepository) DeleteSession(_ context.Context, hash string) error {
	delete(r.sessions, hash)
	return nil
}
func (r *httpRepository) UpdateProfile(_ context.Context, id int64, name, bio string) error {
	u := r.users[id]
	u.DisplayName, u.Bio = name, bio
	r.users[id] = u
	return nil
}
func (r *httpRepository) Video(_ context.Context, id int64) (domain.Video, error) {
	v, ok := r.videos[id]
	if !ok {
		return domain.Video{}, domain.ErrNotFound
	}
	return v, nil
}
func (r *httpRepository) DeleteVideo(_ context.Context, video, actor int64) error {
	v, ok := r.videos[video]
	if !ok {
		return domain.ErrNotFound
	}
	if v.AuthorID != actor {
		return domain.ErrForbidden
	}
	r.deletedVideo = [2]int64{video, actor}
	return nil
}
func (r *httpRepository) DeleteComment(_ context.Context, comment, actor int64) error {
	r.deletedComment = [2]int64{comment, actor}
	return nil
}

// These doubles exercise the legacy HTTP lifecycle; durable quota admission is
// tested against the real SQL repository in its integration suite.
func (*httpRepository) AdoptMedia(context.Context, domain.MediaAsset, bool) error { return nil }
func (*httpRepository) CheckMediaAdmission(context.Context, int64, int64) error   { return nil }
func (*httpRepository) ReleaseMedia(_ context.Context, _ int64, _ string, remove func() error) error {
	return remove()
}
func (*httpRepository) CollectMedia(_ context.Context, _ int64, _ string, _ int64, remove func() error) error {
	return remove()
}
func (*httpRepository) DeferMediaCleanup(context.Context, string, int64, int64) error { return nil }
func (*httpRepository) ExpiredMedia(context.Context, int64, int64, int) ([]domain.MediaAsset, error) {
	return nil, nil
}

type httpMedia struct{ saved int }

func (m *httpMedia) Save(actor int64, kind string, src io.Reader) (string, error) {
	if _, err := io.Copy(io.Discard, src); err != nil {
		return "", err
	}
	m.saved++
	return "/media/7/test.mp4", nil
}
func (*httpMedia) Exists(int64, string) bool                        { return false }
func (*httpMedia) MediaSize(int64, string) (int64, error)           { return 24, nil }
func (*httpMedia) RemoveMedia(int64, string) error                  { return nil }
func (*httpMedia) ExistingMedia() ([]domain.MediaAsset, error)      { return nil, nil }
func (*httpMedia) ServeHTTP(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

func TestStaleTabCannotOperateOnDifferentCookieAccount(t *testing.T) {
	s, h, repo, session := testServer(t)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/me"},
		{"DELETE", "/api/v1/videos/42"},
		{"POST", "/api/v1/auth/logout"},
	} {
		req := httptest.NewRequest(tc.method, "http://example.com"+tc.path, nil)
		req.AddCookie(&http.Cookie{Name: "strata_session", Value: session})
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("X-Strata-User", "8")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "session_changed") || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s returned %d %s", tc.path, w.Code, w.Body)
		}
	}
	if repo.deletedVideo != [2]int64{} || len(repo.sessions) != 1 {
		t.Fatal("stale tab changed the current account")
	}
	r := httptest.NewRequest("GET", "/api/v1/feed", nil)
	r.AddCookie(&http.Cookie{Name: "strata_session", Value: session})
	r.Header.Set("X-Strata-User", "8")
	if _, err := s.viewer(r); !errors.Is(err, errSessionChanged) {
		t.Fatalf("personalized public read crossed account boundary: %v", err)
	}
	r.Header.Set("X-Strata-User", "7")
	if id, err := s.viewer(r); err != nil || id != 7 {
		t.Fatalf("matching account refused: %d %v", id, err)
	}
}

func testServer(t *testing.T) (*Server, http.Handler, *httpRepository, string) {
	t.Helper()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	hash := sha256.Sum256([]byte(token))
	r := &httpRepository{users: map[int64]domain.User{7: {ID: 7, Username: "owner", DisplayName: "Owner", Role: "user", PasswordHash: "private-hash"}, 8: {ID: 8, Username: "other", DisplayName: "Other", Role: "user"}}, sessions: map[string]domain.Session{}, videos: map[int64]domain.Video{42: {ID: 42, AuthorID: 7, Status: "published"}, 43: {ID: 43, AuthorID: 8, Status: "published"}}}
	r.sessions[hex.EncodeToString(hash[:])] = domain.Session{TokenHash: hex.EncodeToString(hash[:]), UserID: 7, ExpiresAt: now.Add(time.Hour).UnixMilli()}
	s := &Server{Repo: r, Core: core.New(r, core.Config{Now: func() time.Time { return now }, PasswordIterations: 100000}), Feed: feed.New(r, feed.NewMemoryCache(), feed.Config{}), Media: &httpMedia{}, SecureCookie: true}
	return s, s.Handler(), r, token
}
func request(h http.Handler, method, path, body, token, origin string, cookie bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://example.com"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		if cookie {
			r.AddCookie(&http.Cookie{Name: "strata_session", Value: token})
		} else {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func assertErrorCode(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status=%d want=%d body=%s", w.Code, status, w.Body.String())
	}
	var got struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("invalid error envelope: %v, body=%s", err, w.Body.String())
	}
	if got.Error.Code != code || got.Error.Message == "" {
		t.Fatalf("error=%+v want=%s", got.Error, code)
	}
}

func TestProtectedEndpointsRejectAnonymous(t *testing.T) {
	for _, test := range []struct{ method, path, body string }{{"GET", "/api/v1/me", ""}, {"PATCH", "/api/v1/me", `{"display_name":"x","bio":""}`}, {"POST", "/api/v1/auth/logout", ""}, {"PUT", "/api/v1/users/8/follow", `{"active":true}`}, {"POST", "/api/v1/videos", `{}`}, {"DELETE", "/api/v1/videos/42", ""}, {"POST", "/api/v1/media", ""}, {"PUT", "/api/v1/videos/42/reactions/like", `{"active":true}`}, {"POST", "/api/v1/videos/42/comments", `{"body":"hi"}`}, {"DELETE", "/api/v1/comments/99", ""}, {"GET", "/api/v1/notifications", ""}, {"POST", "/api/v1/notifications/read", `{"ids":[1]}`}, {"POST", "/api/v1/behaviors", `{}`}, {"GET", "/api/v1/me/favorites", ""}} {
		t.Run(test.method+test.path, func(t *testing.T) {
			_, h, _, _ := testServer(t)
			assertErrorCode(t, request(h, test.method, test.path, test.body, "", "", false), 401, "unauthorized")
		})
	}
}

func TestCookieWritesRequireSameOriginAndBearerCanOmitOrigin(t *testing.T) {
	for _, test := range []struct {
		name, origin string
		cookie       bool
		status       int
	}{{"cookie missing origin", "", true, 403}, {"cookie cross origin", "https://attacker.example", true, 403}, {"cookie same origin", "http://example.com", true, 200}, {"bearer no origin", "", false, 200}, {"bearer cross origin", "https://attacker.example", false, 403}} {
		t.Run(test.name, func(t *testing.T) {
			_, h, r, token := testServer(t)
			w := request(h, "PATCH", "/api/v1/me", `{"display_name":"Updated","bio":"Safe text"}`, token, test.origin, test.cookie)
			if test.status == 403 {
				assertErrorCode(t, w, 403, "forbidden")
				if r.users[7].DisplayName != "Owner" {
					t.Fatal("forbidden request changed profile")
				}
			} else if w.Code != 200 || r.users[7].DisplayName != "Updated" {
				t.Fatalf("valid profile write failed: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestCrossSiteFetchMetadataBlocksWrites(t *testing.T) {
	_, h, r, token := testServer(t)
	req := httptest.NewRequest("PATCH", "http://example.com/api/v1/me", strings.NewReader(`{"display_name":"Updated","bio":""}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assertErrorCode(t, w, 403, "forbidden")
	if r.users[7].DisplayName != "Owner" {
		t.Fatal("cross-site write reached persistence")
	}
}

func TestMeRedactsCredentialsAndSetsSecurityHeaders(t *testing.T) {
	_, h, _, token := testServer(t)
	w := request(h, "GET", "/api/v1/me", "", token, "", true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "private-hash") || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("credential leaked: %s", w.Body)
	}
	for key, want := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY"} {
		if w.Header().Get(key) != want {
			t.Errorf("%s=%q", key, w.Header().Get(key))
		}
	}
	if w.Header().Get("X-Request-ID") == "" || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing request/security headers")
	}
}

func TestStrictJSONAndInputValidation(t *testing.T) {
	for _, test := range []struct{ name, body string }{{"unknown field", `{"display_name":"Owner","bio":"","role":"admin"}`}, {"two JSON documents", `{"display_name":"Owner","bio":""} {}`}, {"trailing garbage", `{"display_name":"Owner","bio":""} nope`}, {"empty display name", `{"display_name":"","bio":""}`}, {"overlong body", `{"display_name":"Owner","bio":"` + strings.Repeat("a", 70<<10) + `"}`}} {
		t.Run(test.name, func(t *testing.T) {
			_, h, r, token := testServer(t)
			assertErrorCode(t, request(h, "PATCH", "/api/v1/me", test.body, token, "", false), 400, "invalid_input")
			if r.users[7].DisplayName != "Owner" {
				t.Fatal("invalid request changed user")
			}
		})
	}
}

func TestNonJSONContentTypeRejected(t *testing.T) {
	_, h, _, token := testServer(t)
	r := httptest.NewRequest("PATCH", "http://example.com/api/v1/me", strings.NewReader(`{"display_name":"Name","bio":""}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	assertErrorCode(t, w, 400, "invalid_input")
}

func TestDeleteOwnershipAndArgumentOrder(t *testing.T) {
	_, h, r, token := testServer(t)
	assertErrorCode(t, request(h, "DELETE", "/api/v1/videos/43", "", token, "", false), 403, "forbidden")
	if r.deletedVideo != [2]int64{} {
		t.Fatal("unauthorized deletion reached write")
	}
	w := request(h, "DELETE", "/api/v1/videos/42", "", token, "", false)
	if w.Code != 200 || r.deletedVideo != [2]int64{42, 7} {
		t.Fatalf("video/actor arguments wrong: %v response=%d %s", r.deletedVideo, w.Code, w.Body)
	}
	w = request(h, "DELETE", "/api/v1/comments/99", "", token, "", false)
	if w.Code != 200 || r.deletedComment != [2]int64{99, 7} {
		t.Fatalf("comment/actor arguments wrong: %v response=%d %s", r.deletedComment, w.Code, w.Body)
	}
}

func TestValidationBeforePersistence(t *testing.T) {
	for _, test := range []struct{ method, path, body string }{{"PUT", "/api/v1/users/8/follow", `{}`}, {"PUT", "/api/v1/users/8/follow", `{"active":null}`}, {"PUT", "/api/v1/videos/42/reactions/like", `{}`}, {"POST", "/api/v1/notifications/read", `{"ids":[0]}`}, {"POST", "/api/v1/notifications/read", `{"ids":[]}`}, {"DELETE", "/api/v1/videos/not-an-id", ""}, {"GET", "/api/v1/videos/42/comments?limit=51", ""}, {"GET", "/api/v1/videos/42/comments?cursor=garbage", ""}, {"GET", "/api/v1/notifications?before_id=-1", ""}} {
		t.Run(test.method+test.path+test.body, func(t *testing.T) {
			_, h, _, token := testServer(t)
			assertErrorCode(t, request(h, test.method, test.path, test.body, token, "", false), 400, "invalid_input")
		})
	}
}

func TestAuthRegistrationLoginLogout(t *testing.T) {
	_, h, _, _ := testServer(t)
	w := request(h, "POST", "/api/v1/auth/register", `{"username":"new_user","password":"long-password-123","display_name":"New User"}`, "", "", false)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "password") {
		t.Fatal("registration leaked credentials")
	}
	w = request(h, "POST", "/api/v1/auth/login", `{"username":"new_user","password":"long-password-123"}`, "", "", false)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("unsafe session cookie: %v", cookies)
	}
	var logged struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &logged); err != nil || logged.Token == "" {
		t.Fatal("missing bearer token")
	}
	if logged.Token != cookies[0].Value {
		t.Fatal("cookie and bearer sessions differ")
	}
	w = request(h, "GET", "/api/v1/me", "", logged.Token, "", false)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w = request(h, "POST", "/api/v1/auth/logout", "", logged.Token, "", false)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if deleted := w.Result().Cookies(); len(deleted) != 1 || deleted[0].MaxAge >= 0 {
		t.Fatal("logout did not expire cookie")
	}
	assertErrorCode(t, request(h, "GET", "/api/v1/me", "", logged.Token, "", false), 401, "unauthorized")
}

func TestReadinessAndLoginRateLimit(t *testing.T) {
	_, h, r, _ := testServer(t)
	r.pingErr = errors.New("DB unavailable")
	w := request(h, "GET", "/readyz", "", "", "", false)
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body)
	}
	w = request(h, "GET", "/healthz", "", "", "", false)
	if w.Code != 200 {
		t.Fatal("liveness depends on DB", w.Code)
	}
	for i := 0; i < 10; i++ {
		w = request(h, "POST", "/api/v1/auth/login", `{}`, "", "", false)
		if w.Code != 401 {
			t.Fatalf("attempt %d unexpectedly %d", i, w.Code)
		}
	}
	w = request(h, "POST", "/api/v1/auth/login", `{}`, "", "", false)
	assertErrorCode(t, w, 429, "rate_limited")
}

func TestMultipartUploadRequiresCompleteBody(t *testing.T) {
	_, h, _, token := testServer(t)
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	p, err := m.CreateFormFile("video", "test.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Write([]byte("pretend media handled by stub")); err != nil {
		t.Fatal(err)
	}
	// Terminate the first part correctly, then provide a malformed second part.
	// Save can read the first part successfully, so NextPart must distinguish
	// this malformed MIME header from a clean io.EOF at the closing boundary.
	body.WriteString("\r\n--" + m.Boundary() + "\r\nMalformedHeaderWithoutColon\r\n\r\nbad")
	r := httptest.NewRequest("POST", "http://example.com/api/v1/media", &body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	assertErrorCode(t, w, 400, "invalid_input")
}
