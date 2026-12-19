package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"strata/internal/core"
	"strata/internal/domain"
)

type retainedSSERepo struct {
	*socialHTTPRepo
	events []domain.RealtimeEvent
}

func (r *retainedSSERepo) RealtimeEvents(_ context.Context, _ int64, after int64, _ int) ([]domain.RealtimeEvent, error) {
	var result []domain.RealtimeEvent
	for _, event := range r.events {
		if event.ID > after {
			result = append(result, event)
		}
	}
	return result, nil
}

type finishSSEWriter struct {
	*httptest.ResponseRecorder
	marker   string
	cancel   context.CancelFunc
	deadline time.Time
	writes   int
}

func (w *finishSSEWriter) SetWriteDeadline(t time.Time) error {
	w.deadline = t
	if !t.IsZero() {
		w.writes++
	}
	return nil
}

func (w *finishSSEWriter) Flush() {
	w.ResponseRecorder.Flush()
	if strings.Contains(w.Body.String(), w.marker) {
		w.cancel()
	}
}

func TestSSERetentionGapRefreshesBothViewsAtCurrentHead(t *testing.T) {
	for _, test := range []struct {
		name, want, unwanted string
		head                 int64
		events               []domain.RealtimeEvent
	}{
		{"prefix removed", "id: 5\nevent: snapshot", "event: message", 5, []domain.RealtimeEvent{{ID: 4, Kind: "message"}, {ID: 5, Kind: "notification"}}},
		{"middle removed", "id: 4\nevent: snapshot", "id: 4\nevent: message", 4, []domain.RealtimeEvent{{ID: 2, Kind: "message"}, {ID: 4, Kind: "message"}}},
		{"all tail removed", "id: 3\nevent: snapshot", "event: message", 3, nil},
		{"contiguous preserved", "id: 3\nevent: notification", "id: 3\nevent: snapshot", 3, []domain.RealtimeEvent{{ID: 2, Kind: "message"}, {ID: 3, Kind: "notification"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, _, base, token := socialServer(t)
			base.head = test.head
			repo := &retainedSSERepo{base, test.events}
			s.Repo, s.Core = repo, core.New(repo, core.Config{})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "http://example.com/api/v1/events", nil).WithContext(ctx)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Last-Event-ID", "1")
			w := &finishSSEWriter{ResponseRecorder: httptest.NewRecorder(), marker: test.want, cancel: cancel}
			s.Handler().ServeHTTP(w, req)
			if w.writes == 0 || !w.deadline.IsZero() {
				t.Fatal("SSE write deadline must cover each flush, but not the idle interval")
			}
			if w.Code != 200 || !strings.Contains(w.Body.String(), test.want) || strings.Contains(w.Body.String(), test.unwanted) {
				t.Fatalf("retention replay %d: %s", w.Code, w.Body.String())
			}
		})
	}
}
