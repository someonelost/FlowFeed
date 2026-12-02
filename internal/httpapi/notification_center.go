package httpapi

import (
	"net/http"
	"strconv"

	"flowfeed/internal/domain"
)

func (s *Server) registerActivityRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/me/notification-center", s.require(http.HandlerFunc(s.notificationCenter)))
	mux.Handle("GET /api/v1/me/notification-summary", s.require(http.HandlerFunc(s.notificationSummary)))
	mux.Handle("POST /api/v1/me/notification-center/read", s.require(http.HandlerFunc(s.readNotificationCenter)))
}

func (s *Server) notificationRepository(w http.ResponseWriter) (domain.NotificationRepository, bool) {
	repo, ok := s.Repo.(domain.NotificationRepository)
	if !ok {
		respond(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"code": "unavailable", "message": "通知服务暂时不可用，请稍后重试。"}})
	}
	return repo, ok
}

func (s *Server) notificationCenter(w http.ResponseWriter, r *http.Request) {
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	var before int64
	if raw := r.URL.Query().Get("before_id"); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			fail(w, domain.ErrInvalid)
			return
		}
	}
	repo, ok := s.notificationRepository(w)
	if !ok {
		return
	}
	items, err := repo.NotificationEntries(r.Context(), actor(r), before, n+1)
	if err != nil {
		fail(w, err)
		return
	}
	summary, err := repo.NotificationSummary(r.Context(), actor(r))
	if err != nil {
		fail(w, err)
		return
	}
	more := len(items) > n
	if more {
		items = items[:n]
	}
	if items == nil {
		items = []domain.NotificationEntry{}
	}
	var next int64
	if more {
		next = items[len(items)-1].ID
	}
	respond(w, http.StatusOK, map[string]any{"items": items, "has_more": more, "next_before_id": next, "unread_count": summary.UnreadCount, "through_id": summary.ThroughID})
}

func (s *Server) notificationSummary(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.notificationRepository(w)
	if !ok {
		return
	}
	summary, err := repo.NotificationSummary(r.Context(), actor(r))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, summary)
}

func (s *Server) readNotificationCenter(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs       []int64 `json:"ids"`
		ThroughID *int64  `json:"through_id"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	if (len(in.IDs) == 0) == (in.ThroughID == nil) || len(in.IDs) > 100 {
		fail(w, domain.ErrInvalid)
		return
	}
	for _, id := range in.IDs {
		if id <= 0 {
			fail(w, domain.ErrInvalid)
			return
		}
	}
	if in.ThroughID != nil && *in.ThroughID <= 0 {
		fail(w, domain.ErrInvalid)
		return
	}
	repo, ok := s.notificationRepository(w)
	if !ok {
		return
	}
	var err error
	if in.ThroughID != nil {
		err = repo.ReadNotificationsThrough(r.Context(), actor(r), *in.ThroughID)
	} else {
		err = s.Repo.MarkNotificationsRead(r.Context(), actor(r), in.IDs)
	}
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]bool{"ok": true})
}
