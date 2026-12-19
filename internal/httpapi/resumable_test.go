package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"strata/internal/core"
	"strata/internal/domain"
	"strata/internal/media"
)

type resumableRepository struct {
	*httpRepository
	mu        sync.Mutex
	items     map[string]domain.Upload
	mutations int
}

func (r *resumableRepository) CreateUpload(_ context.Context, u domain.Upload, _ func(domain.Upload) bool) (domain.Upload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[u.ID] = u
	return u, nil
}
func (r *resumableRepository) Upload(_ context.Context, actor int64, id string) (domain.Upload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.items[id]
	if !ok || u.UserID != actor {
		return u, domain.ErrNotFound
	}
	return u, nil
}
func (r *resumableRepository) Uploads(_ context.Context, actor, now int64) ([]domain.Upload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []domain.Upload{}
	for _, u := range r.items {
		if u.UserID == actor && u.Status == "receiving" && u.ExpiresAt > now {
			out = append(out, u)
		}
	}
	return out, nil
}
func (r *resumableRepository) MutateUpload(_ context.Context, actor int64, id string, fn func(*domain.Upload) error) (domain.Upload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mutations++
	u, ok := r.items[id]
	if !ok || u.UserID != actor {
		return u, domain.ErrNotFound
	}
	u.Parts = append([]domain.UploadPart{}, u.Parts...)
	if err := fn(&u); err != nil {
		return u, err
	}
	r.items[id] = u
	return u, nil
}

func TestResumableOversizedBodyNeverOpensMutation(t *testing.T) {
	_, h, repo, token := resumableHTTP(t)
	u := createResumable(t, h, token)
	response := rawPart(h, "/api/v1/uploads/"+u.ID+"/parts/0", token, u.SHA256, make([]byte, domain.UploadChunkSize+1))
	if response.Code != 413 || repo.mutations != 0 {
		t.Fatalf("oversized body status=%d mutations=%d", response.Code, repo.mutations)
	}
}
func (r *resumableRepository) MutateUploadBudget(ctx context.Context, actor int64, id string, fn func(*domain.Upload) error) (domain.Upload, error) {
	return r.MutateUpload(ctx, actor, id, fn)
}
func (r *resumableRepository) FinishUploadCleanup(ctx context.Context, actor int64, id string, _ domain.UploadFiles) (bool, error) {
	changed := false
	_, err := r.MutateUpload(ctx, actor, id, func(u *domain.Upload) error {
		switch u.Status {
		case "cancelling":
			u.Status, changed = "cancelled", true
		case "expiring":
			u.Status, changed = "expired", true
		}
		return nil
	})
	return changed && err == nil, err
}
func (*resumableRepository) DeferUploadCleanup(context.Context, string, int64, int64) error {
	return nil
}
func (r *resumableRepository) ExpiredUploads(_ context.Context, now int64, limit int) ([]domain.Upload, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []domain.Upload{}
	for _, u := range r.items {
		if u.Status == "receiving" && u.ExpiresAt <= now {
			out = append(out, u)
		}
	}
	return out, nil
}

func resumableHTTP(t *testing.T) (*Server, http.Handler, *resumableRepository, string) {
	t.Helper()
	s, _, base, token := testServer(t)
	repo := &resumableRepository{httpRepository: base, items: map[string]domain.Upload{}}
	s.Repo = repo
	s.Core = core.New(repo, core.Config{})
	files, err := media.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Media = files
	// Existing test sessions use a fixed clock; extend only the test credential.
	for key, se := range base.sessions {
		se.ExpiresAt = domain.NowMS() + 3600000
		base.sessions[key] = se
	}
	mux := http.NewServeMux()
	s.registerUploadRoutes(mux)
	return s, s.middleware(mux), repo, token
}
func resumableBody() []byte {
	return []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
}
func bodyDigest(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }
func rawPart(h http.Handler, path, token, digest string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest("PUT", "http://example.com"+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Chunk-SHA256", digest)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func createResumable(t *testing.T, h http.Handler, token string) domain.Upload {
	t.Helper()
	input := domain.UploadInput{Filename: "fixture.mp4", Kind: "video", MIME: "video/mp4", Size: int64(len(resumableBody())), SHA256: bodyDigest(resumableBody())}
	body, _ := json.Marshal(input)
	w := request(h, "POST", "/api/v1/uploads", string(body), token, "", false)
	if w.Code != 201 {
		t.Fatalf("create %d %s", w.Code, w.Body.String())
	}
	var u domain.Upload
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestResumableHTTPCompleteReplayAndOwnerBoundary(t *testing.T) {
	s, h, repo, token := resumableHTTP(t)
	u := createResumable(t, h, token)
	path := "/api/v1/uploads/" + u.ID
	if w := request(h, "GET", path, "", "", "", false); w.Code != 401 {
		t.Fatalf("unauthorized %d", w.Code)
	}
	if w := rawPart(h, path+"/parts/0", token, strings.Repeat("0", 64), resumableBody()); w.Code != 400 {
		t.Fatalf("corrupt part %d", w.Code)
	}
	for range 2 {
		if w := rawPart(h, path+"/parts/0", token, u.SHA256, resumableBody()); w.Code != 200 {
			t.Fatalf("part %d %s", w.Code, w.Body.String())
		}
	}
	var mediaPath string
	for range 2 {
		w := request(h, "POST", path+"/complete", "", token, "", false)
		if w.Code != 200 {
			t.Fatalf("complete %d %s", w.Code, w.Body.String())
		}
		var response struct {
			Path string `json:"media_path"`
		}
		json.Unmarshal(w.Body.Bytes(), &response)
		if mediaPath != "" && response.Path != mediaPath {
			t.Fatal("completion made duplicate media")
		}
		mediaPath = response.Path
	}
	if !s.Media.Exists(7, mediaPath) {
		t.Fatal("completed file absent")
	}
	if w := request(h, "DELETE", path, "", token, "", false); w.Code != 409 {
		t.Fatalf("completed media cancelled: %d", w.Code)
	}
	for key, se := range repo.sessions {
		se.UserID = 8
		repo.sessions[key] = se
	}
	if w := request(h, "GET", path, "", token, "", false); w.Code != 404 {
		t.Fatalf("another owner read session: %d", w.Code)
	}
	if w := rawPart(h, path+"/parts/0", token, u.SHA256, resumableBody()); w.Code != 404 {
		t.Fatalf("another owner wrote session: %d", w.Code)
	}
	if !s.Media.Exists(7, mediaPath) {
		t.Fatal("owner failure deleted completed file")
	}
}

func TestResumableCancelMatchesAttempt(t *testing.T) {
	_, h, repo, token := resumableHTTP(t)
	u := createResumable(t, h, token)
	cancel := func(created string, want int) {
		t.Helper()
		r := httptest.NewRequest("DELETE", "/api/v1/uploads/"+u.ID, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Upload-Created-At", created)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || (want != 200 && repo.items[u.ID].Status != "receiving") {
			t.Fatalf("cancel %q: got %d %s, status %s", created, w.Code, w.Body, repo.items[u.ID].Status)
		}
	}
	cancel(strconv.FormatInt(u.CreatedAt-1, 10), 409)
	cancel("0", 400)
	cancel("", 400)
	cancel(strconv.FormatInt(u.CreatedAt, 10), 200)
}

func TestResumableHTTPIncompleteExpiryAndCancellation(t *testing.T) {
	s, h, repo, token := resumableHTTP(t)
	u := createResumable(t, h, token)
	path := "/api/v1/uploads/" + u.ID
	if w := request(h, "POST", path+"/complete", "", token, "", false); w.Code != 400 {
		t.Fatalf("incomplete accepted: %d", w.Code)
	}
	if w := rawPart(h, path+"/parts/1", token, u.SHA256, resumableBody()); w.Code != 400 {
		t.Fatalf("outside part accepted: %d", w.Code)
	}
	if w := rawPart(h, path+"/parts/0", token, u.SHA256, resumableBody()); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	u = repo.items[u.ID]
	u.ExpiresAt = domain.NowMS() - 1
	repo.items[u.ID] = u
	if w := request(h, "GET", path, "", token, "", false); w.Code != 410 {
		t.Fatalf("expired session %d", w.Code)
	}
	count, err := s.Core.CleanupExpiredUploads(context.Background(), s.Media.(domain.UploadFiles), 10)
	if err != nil || count != 1 || repo.items[u.ID].Status != "expired" {
		t.Fatalf("cleanup count=%d err=%v", count, err)
	}
	if w := request(h, "GET", path, "", token, "", false); w.Code != 410 {
		t.Fatalf("collected expiry GET=%d", w.Code)
	}
	if w := rawPart(h, path+"/parts/0", token, u.SHA256, resumableBody()); w.Code != 410 {
		t.Fatalf("collected expiry PUT=%d", w.Code)
	}
	if w := request(h, "POST", path+"/complete", "", token, "", false); w.Code != 410 {
		t.Fatalf("collected expiry completion=%d", w.Code)
	}
	u = createResumable(t, h, token)
	path = "/api/v1/uploads/" + u.ID
	if w := request(h, "DELETE", path, "", token, "", false); w.Code != 200 {
		t.Fatalf("cancel failed %d", w.Code)
	}
	if w := request(h, "POST", path+"/complete", "", token, "", false); w.Code != 409 {
		t.Fatalf("cancelled session completed %d", w.Code)
	}
}
