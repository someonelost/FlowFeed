package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"flowfeed/internal/core"
	"flowfeed/internal/domain"
	"flowfeed/internal/realtime"
)

type socialHTTPRepo struct {
	*httpRepository
	domain.SocialRepository
	mutual    bool
	sends     int
	lastActor int64
	head      int64
	denied    atomic.Bool
}

func (r *socialHTTPRepo) Session(ctx context.Context, hash string) (domain.Session, error) {
	if r.denied.Load() {
		return domain.Session{}, domain.ErrNotFound
	}
	return r.httpRepository.Session(ctx, hash)
}

func (r *socialHTTPRepo) SendDirectMessage(_ context.Context, a, b int64, body, id string, at int64) (domain.DirectMessage, error) {
	r.sends++
	if !r.mutual {
		return domain.DirectMessage{}, domain.ErrForbidden
	}
	return domain.DirectMessage{ID: 3, SenderID: a, RecipientID: b, Body: body, CreatedAt: at}, nil
}
func (r *socialHTTPRepo) DirectMessages(_ context.Context, a, b, before int64, n int) ([]domain.DirectMessage, error) {
	r.lastActor = a
	return []domain.DirectMessage{{ID: 2, SenderID: b, RecipientID: a, Body: "hello"}}, nil
}
func (r *socialHTTPRepo) UnreadMessages(context.Context, int64) (int64, error) { return 1, nil }
func (r *socialHTTPRepo) Conversations(_ context.Context, a, before int64, n int) ([]domain.Conversation, error) {
	r.lastActor = a
	return []domain.Conversation{{Peer: domain.User{ID: 8, DisplayName: "其他用户", PasswordHash: "private-hash"}, LastMessage: domain.DirectMessage{ID: 3}, UnreadCount: 1}}, nil
}
func (r *socialHTTPRepo) ReadDirectMessages(_ context.Context, a, b, through, at int64) error {
	r.lastActor = a
	return nil
}
func (r *socialHTTPRepo) RealtimeHead(context.Context, int64) (int64, error) { return r.head, nil }
func (r *socialHTTPRepo) RealtimeEvents(_ context.Context, a, after int64, n int) ([]domain.RealtimeEvent, error) {
	r.lastActor = a
	out := []domain.RealtimeEvent{}
	for _, e := range []domain.RealtimeEvent{{ID: 2, Kind: "message"}, {ID: 3, Kind: "notification"}} {
		if e.ID > after {
			out = append(out, e)
		}
	}
	return out, nil
}

func socialServer(t *testing.T) (*Server, http.Handler, *socialHTTPRepo, string) {
	t.Helper()
	s, _, base, token := testServer(t)
	for key, se := range base.sessions {
		se.ExpiresAt = time.Now().Add(time.Hour).UnixMilli()
		base.sessions[key] = se
	}
	r := &socialHTTPRepo{httpRepository: base, head: 3}
	s.Repo = r
	s.Core = core.New(r, core.Config{})
	s.Stream = realtime.New(nil)
	return s, s.Handler(), r, token
}
func TestSocialHTTPRequiresMutualFollowAndValidMessage(t *testing.T) {
	_, h, r, token := socialServer(t)
	w := request(h, "POST", "/api/v1/users/8/messages", `{"body":"独立私信","request_id":"one"}`, token, "", false)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "互相关注") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.mutual = true
	w = request(h, "POST", "/api/v1/users/8/messages", `{"body":"  独立私信  ","request_id":"one"}`, token, "", false)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"body":"独立私信"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	before := r.sends
	for _, body := range []string{`{"body":"内容"}`, `{"body":" ","request_id":"id"}`, `{"body":"内容","request_id":"a/b"}`, `{"body":"内容","request_id":"id","other":true}`} {
		if w = request(h, "POST", "/api/v1/users/8/messages", body, token, "", false); w.Code != 400 {
			t.Fatalf("invalid body %s: %d", body, w.Code)
		}
	}
	if r.sends != before {
		t.Fatal("invalid request reached storage")
	}
}
func TestSocialHTTPPrivatePagingAndCookieOrigin(t *testing.T) {
	_, h, r, token := socialServer(t)
	for _, path := range []string{"/api/v1/me/conversations", "/api/v1/me/message-summary", "/api/v1/users/8/messages", "/api/v1/events"} {
		if w := request(h, "GET", path, "", "", "", false); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
	w := request(h, "GET", "/api/v1/me/conversations?limit=1", "", token, "", false)
	if w.Code != 200 || r.lastActor != 7 || strings.Contains(w.Body.String(), "private-hash") {
		t.Fatalf("conversation %d %s", w.Code, w.Body)
	}
	if summary := request(h, "GET", "/api/v1/me/message-summary", "", token, "", false); summary.Code != 200 || !strings.Contains(summary.Body.String(), `"unread_count":1`) {
		t.Fatalf("summary %d %s", summary.Code, summary.Body)
	}
	for _, path := range []string{"/api/v1/users/8/messages?limit=1&limit=2", "/api/v1/me/conversations?cursor=0", "/api/v1/users/7/messages"} {
		if w = request(h, "GET", path, "", token, "", false); w.Code != 400 {
			t.Fatal(path, w.Code)
		}
	}
	w = request(h, "POST", "/api/v1/users/8/messages/read", `{"through_id":5}`, token, "", true)
	if w.Code != 403 {
		t.Fatal("cookie write without origin accepted", w.Code)
	}
	w = request(h, "POST", "/api/v1/users/8/messages/read", `{"through_id":5}`, token, "http://example.com", true)
	if w.Code != 200 || r.lastActor != 7 {
		t.Fatal("read owner mismatch", w.Code)
	}
}
func TestSSEReplayFlushesThroughMiddlewareAndIsOwnerScoped(t *testing.T) {
	_, h, r, token := socialServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest("GET", "http://example.com/api/v1/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != 200 || !w.Flushed || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") || r.lastActor != 7 {
		t.Fatalf("SSE %d %s", w.Code, body)
	}
	if !strings.Contains(body, "id: 1\nevent: snapshot") || !strings.Contains(body, "id: 2\nevent: message") || !strings.Contains(body, "id: 3\nevent: notification") {
		t.Fatal("replay sequence incorrect", body)
	}
	if strings.Contains(body, "hello") || strings.Contains(body, "private-hash") {
		t.Fatal("SSE unexpectedly contains private record payload")
	}
}
func TestSSERejectsMalformedCursorAndBoundsConnections(t *testing.T) {
	s, h, _, token := socialServer(t)
	for _, cursor := range []string{"-1", "bad", "4"} {
		req := httptest.NewRequest("GET", "http://example.com/api/v1/events", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Last-Event-ID", cursor)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Fatal(cursor, w.Code)
		}
	}
	for n := 0; n < 3; n++ {
		_, cancel, err := s.Stream.Subscribe(7)
		if err != nil {
			t.Fatal(err)
		}
		defer cancel()
	}
	if w := request(h, "GET", "/api/v1/events", "", token, "", false); w.Code != 429 {
		t.Fatal("excess stream accepted", w.Code)
	}
	if w := request(h, "GET", "/api/v1/events?token=not-allowed", "", token, "", false); w.Code != 400 {
		t.Fatal("credential query accepted", w.Code)
	}
}

func TestSSELargeReplayCoalescesToCurrentSnapshot(t *testing.T) {
	_, h, r, token := socialServer(t)
	r.head = 10000
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest("GET", "http://example.com/api/v1/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "id: 10000\nevent: snapshot") || strings.Contains(w.Body.String(), "event: message") {
		t.Fatal("unbounded replay was not coalesced", w.Body.String())
	}
}

type signalSSEWriter struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (w *signalSSEWriter) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}

func TestSSEWakeRechecksRevokedSessionBeforeReadingEvents(t *testing.T) {
	s, h, r, token := socialServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequest("GET", "http://example.com/api/v1/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", "1")
	w := &signalSSEWriter{httptest.NewRecorder(), make(chan struct{}, 8)}
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(w, req) }()
	for n := 0; n < 3; n++ {
		select {
		case <-w.flushed:
		case <-ctx.Done():
			t.Fatal("initial SSE replay did not flush")
		}
	}
	r.denied.Store(true)
	s.Stream.Notify(context.Background(), 7)
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("revoked session continued waiting after wake")
	}
}
