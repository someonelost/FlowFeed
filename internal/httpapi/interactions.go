package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"strata/internal/domain"
	"strata/internal/feed"
)

func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Active    *bool  `json:"active"`
		RequestID string `json:"request_id"`
	}
	if err = decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.Active == nil {
		fail(w, domain.ErrInvalid)
		return
	}
	command, err := s.Core.SubmitReaction(r.Context(), actor(r), vid, r.PathValue("kind"), *in.Active, in.RequestID)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/reaction-commands/"+command.ID)
	respond(w, http.StatusAccepted, map[string]any{"accepted": true, "command": command})
}

func (s *Server) reactionCommand(w http.ResponseWriter, r *http.Request) {
	command, err := s.Core.ReactionCommand(r.Context(), actor(r), r.PathValue("command"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, command)
}
func (s *Server) comments(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	scope := "comments:" + strconv.FormatInt(vid, 10)
	c, err := feed.DecodeCursor(r.URL.Query().Get("cursor"), scope)
	if err != nil {
		fail(w, err)
		return
	}
	rows, authors, more, err := s.Core.ListComments(r.Context(), vid, c, n)
	if err != nil {
		fail(w, err)
		return
	}
	next := ""
	if more {
		last := rows[len(rows)-1]
		next = feed.EncodeCursor(domain.Cursor{Time: last.CreatedAt, ID: last.ID}, scope)
	}
	respond(w, 200, map[string]any{"items": rows, "authors": authors, "has_more": more, "next_cursor": next})
}
func (s *Server) comment(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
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
	c, err := s.Core.CreateComment(r.Context(), actor(r), vid, in.Body, in.RequestID)
	if err != nil {
		fail(w, err)
		return
	}
	_ = s.Feed.Invalidate(r.Context(), vid)
	respond(w, 201, c)
}
func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	cid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err = s.Core.DeleteComment(r.Context(), actor(r), cid); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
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
	items, err := s.Repo.Notifications(r.Context(), actor(r), before, n+1)
	if err != nil {
		fail(w, err)
		return
	}
	more := len(items) > n
	if more {
		items = items[:n]
	}
	var next int64
	if more {
		next = items[len(items)-1].ID
	}
	respond(w, 200, map[string]any{"items": items, "has_more": more, "next_before_id": next})
}
func (s *Server) readNotifications(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 100 {
		fail(w, domain.ErrInvalid)
		return
	}
	for _, id := range in.IDs {
		if id < 1 {
			fail(w, domain.ErrInvalid)
			return
		}
	}
	if err := s.Repo.MarkNotificationsRead(r.Context(), actor(r), in.IDs); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (s *Server) behavior(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID         string `json:"id"`
		VideoID    int64  `json:"video_id"`
		Kind       string `json:"kind"`
		Duration   int64  `json:"duration_ms"`
		OccurredAt int64  `json:"occurred_at"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	if !s.allow(r, "behavior", 30, 60) {
		rateLimited(w)
		return
	}
	err := s.Core.RecordBehavior(r.Context(), actor(r), domain.Behavior{ID: in.ID, VideoID: in.VideoID, Kind: strings.TrimSpace(in.Kind), Duration: in.Duration, OccurredAt: in.OccurredAt})
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 202, map[string]any{"accepted": true, "server_time": time.Now().UnixMilli()})
}
