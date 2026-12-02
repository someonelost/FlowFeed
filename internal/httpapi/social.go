package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"flowfeed/internal/domain"
)

func (s *Server) registerSocialRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/me/conversations", s.require(http.HandlerFunc(s.conversations)))
	mux.Handle("GET /api/v1/me/message-summary", s.require(http.HandlerFunc(s.messageSummary)))
	mux.Handle("GET /api/v1/users/{id}/messages", s.require(http.HandlerFunc(s.messages)))
	mux.Handle("POST /api/v1/users/{id}/messages", s.require(http.HandlerFunc(s.sendMessage)))
	mux.Handle("POST /api/v1/users/{id}/messages/read", s.require(http.HandlerFunc(s.readMessages)))
	mux.Handle("GET /api/v1/events", s.require(http.HandlerFunc(s.events)))
}
func (s *Server) socialRepository(w http.ResponseWriter) (domain.SocialRepository, bool) {
	repo, ok := s.Repo.(domain.SocialRepository)
	if !ok {
		respond(w, 503, map[string]any{"error": map[string]string{"code": "unavailable", "message": "消息服务暂时不可用，请稍后重试。"}})
	}
	return repo, ok
}
func positiveQuery(r *http.Request, name string) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 {
		return 0, domain.ErrInvalid
	}
	return n, nil
}
func (s *Server) conversations(w http.ResponseWriter, r *http.Request) {
	if !discoveryQuery(r, "cursor", "limit") {
		fail(w, domain.ErrInvalid)
		return
	}
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	before, err := positiveQuery(r, "cursor")
	if err != nil {
		fail(w, err)
		return
	}
	repo, ok := s.socialRepository(w)
	if !ok {
		return
	}
	rows, err := repo.Conversations(r.Context(), actor(r), before, n+1)
	if err != nil {
		fail(w, err)
		return
	}
	unread, err := repo.UnreadMessages(r.Context(), actor(r))
	if err != nil {
		fail(w, err)
		return
	}
	more := len(rows) > n
	next := ""
	if more {
		rows = rows[:n]
		next = strconv.FormatInt(rows[n-1].LastMessage.ID, 10)
	}
	if rows == nil {
		rows = []domain.Conversation{}
	}
	respond(w, 200, map[string]any{"items": rows, "has_more": more, "next_cursor": next, "total_unread": unread})
}

func (s *Server) messageSummary(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		fail(w, domain.ErrInvalid)
		return
	}
	repo, ok := s.socialRepository(w)
	if !ok {
		return
	}
	count, err := repo.UnreadMessages(r.Context(), actor(r))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]int64{"unread_count": count})
}
func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	if !discoveryQuery(r, "before_id", "limit") {
		fail(w, domain.ErrInvalid)
		return
	}
	peer, err := id(r)
	if err != nil || peer == actor(r) {
		fail(w, domain.ErrInvalid)
		return
	}
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	before, err := positiveQuery(r, "before_id")
	if err != nil {
		fail(w, err)
		return
	}
	repo, ok := s.socialRepository(w)
	if !ok {
		return
	}
	rows, err := repo.DirectMessages(r.Context(), actor(r), peer, before, n+1)
	if err != nil {
		fail(w, err)
		return
	}
	more := len(rows) > n
	var next int64
	if more {
		rows = rows[:n]
		next = rows[n-1].ID
	}
	if rows == nil {
		rows = []domain.DirectMessage{}
	}
	respond(w, 200, map[string]any{"items": rows, "has_more": more, "next_before_id": next})
}
func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	if !s.allow(r, "message-send:"+strconv.FormatInt(actor(r), 10), 2, 8) {
		rateLimited(w)
		return
	}
	peer, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Body      string `json:"body"`
		RequestID string `json:"request_id"`
	}
	if err = decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	message, err := s.Core.SendMessage(r.Context(), actor(r), peer, in.Body, in.RequestID)
	if errors.Is(err, domain.ErrForbidden) {
		respond(w, 403, map[string]any{"error": map[string]string{"code": "mutual_follow_required", "message": "互相关注后才能发送私信。"}})
		return
	}
	if errors.Is(err, domain.ErrInvalid) {
		respond(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": "消息须为 1～2000 个字符，且必须提供有效的请求编号。"}})
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 201, message)
}
func (s *Server) readMessages(w http.ResponseWriter, r *http.Request) {
	peer, err := id(r)
	if err != nil || peer == actor(r) {
		fail(w, domain.ErrInvalid)
		return
	}
	var in struct {
		ThroughID int64 `json:"through_id"`
	}
	if err = decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.ThroughID <= 0 {
		fail(w, domain.ErrInvalid)
		return
	}
	repo, ok := s.socialRepository(w)
	if !ok {
		return
	}
	if err = repo.ReadDirectMessages(r.Context(), actor(r), peer, in.ThroughID, domain.NowMS()); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
