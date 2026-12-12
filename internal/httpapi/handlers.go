package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"flowfeed/internal/domain"
	"flowfeed/internal/feed"
	"flowfeed/internal/media"
)

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.take("register:global", 4, 60, time.Now()) || !s.allow(r, "register", 0.1, 5) {
		rateLimited(w)
		return
	}
	var in struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	u, err := s.Core.Register(r.Context(), in.Username, in.Password, in.DisplayName)
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			respond(w, http.StatusConflict, map[string]any{"error": map[string]string{"code": "conflict", "message": "该用户名已被使用，请换一个。"}})
			return
		}
		fail(w, err)
		return
	}
	respond(w, 201, u)
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.take("login:global", 8, 100, time.Now()) || !s.allow(r, "login", 0.2, 10) {
		rateLimited(w)
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	t, u, err := s.Core.Login(r.Context(), in.Username, in.Password)
	if err != nil {
		if errors.Is(err, domain.ErrUnauthorized) {
			respond(w, http.StatusUnauthorized, map[string]any{"error": map[string]string{"code": "unauthorized", "message": "用户名或密码错误，请重新输入。"}})
			return
		}
		fail(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "flowfeed_session", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.SecureCookie, MaxAge: 7 * 24 * 3600})
	respond(w, 200, map[string]any{"token": t, "user": u})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie("flowfeed_session"); err != nil && r.Header.Get("Authorization") == "" {
		fail(w, domain.ErrUnauthorized)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && r.Header.Get("Origin") == "" {
		fail(w, domain.ErrForbidden)
		return
	}
	if r.Header.Get("Authorization") != "" {
		if _, err := s.Core.Authenticate(r.Context(), token(r)); err != nil {
			fail(w, err)
			return
		}
	}
	if t := token(r); t != "" || r.Header.Get("Authorization") != "" {
		if err := s.Core.Logout(r.Context(), t); err != nil && (r.Header.Get("Authorization") != "" || !errors.Is(err, domain.ErrUnauthorized)) {
			fail(w, err)
			return
		}
	}
	s.clearSessionCookie(w)
	respond(w, 200, map[string]bool{"ok": true})
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(authKey{}).(principal)
	respond(w, 200, p.user)
}
func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DisplayName string `json:"display_name"`
		Bio         string `json:"bio"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	u, err := s.Core.UpdateProfile(r.Context(), actor(r), in.DisplayName, in.Bio)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, u)
}
func (s *Server) user(w http.ResponseWriter, r *http.Request) {
	uid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	u, err := s.Repo.User(r.Context(), uid)
	if err != nil {
		fail(w, err)
		return
	}
	count, err := s.Repo.FollowerCount(r.Context(), uid)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"user": u, "followers": count})
}
func (s *Server) follow(w http.ResponseWriter, r *http.Request) {
	target, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Active *bool `json:"active"`
	}
	if err = decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.Active == nil {
		fail(w, domain.ErrInvalid)
		return
	}
	changed, err := s.Core.Follow(r.Context(), actor(r), target, *in.Active)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"changed": changed, "active": *in.Active})
}
func (s *Server) followingIDs(w http.ResponseWriter, r *http.Request) {
	ids, err := s.Repo.FollowingIDs(r.Context(), actor(r))
	if err != nil {
		fail(w, err)
		return
	}
	if ids == nil {
		ids = []int64{}
	}
	respond(w, 200, map[string]any{"ids": ids})
}
func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	if !discoveryQuery(r, "mode", "limit", "cursor") {
		fail(w, domain.ErrInvalid)
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode != "" && mode != "discover" && mode != "following" {
		fail(w, domain.ErrInvalid)
		return
	}
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	viewer, err := s.viewer(r)
	if err != nil {
		fail(w, err)
		return
	}
	var p domain.Page
	if mode == "following" {
		if viewer == 0 {
			fail(w, domain.ErrUnauthorized)
			return
		}
		p, err = s.Feed.Following(r.Context(), viewer, r.URL.Query().Get("cursor"), n)
	} else {
		p, err = s.Feed.Discover(r.Context(), viewer, r.URL.Query().Get("cursor"), n)
	}
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, p)
}
func (s *Server) hot(w http.ResponseWriter, r *http.Request) {
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	viewer, err := s.viewer(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.Feed.Hot(r.Context(), viewer, r.URL.Query().Get("cursor"), n)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, p)
}
func (s *Server) author(w http.ResponseWriter, r *http.Request) {
	author, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	viewer, err := s.viewer(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.Feed.Author(r.Context(), viewer, author, r.URL.Query().Get("cursor"), n)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, p)
}
func (s *Server) favorites(w http.ResponseWriter, r *http.Request) {
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.Feed.Favorites(r.Context(), actor(r), r.URL.Query().Get("cursor"), n)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, p)
}
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	release, ok := acquireMediaWrite(w, r)
	if !ok {
		return
	}
	defer release()
	if err := s.Core.CheckMediaAdmission(r.Context(), actor(r), 1); err != nil {
		uploadFail(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, media.MaxVideoSize+media.MaxCoverSize+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, domain.ErrInvalid)
		return
	}
	paths := map[string]string{}
	files, managed := s.Media.(domain.MediaFiles)
	complete := false
	defer func() {
		if complete || !managed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, path := range paths {
			if err := s.Core.ReleaseMedia(cleanup, actor(r), path, files); err != nil {
				mediaWritesDegraded.Store(true)
				if s.Metrics != nil {
					s.Metrics.MediaWritesDisabled.Store(true)
				}
				slog.Error("legacy media cleanup failed; media writes disabled until reconciliation and restart", "error", err)
			}
		}
	}()
	for i := 0; ; i++ {
		p, e := reader.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil || i >= 2 {
			if p != nil {
				_ = p.Close()
			}
			fail(w, fmt.Errorf("%w: malformed or excessive multipart parts", domain.ErrInvalid))
			return
		}
		kind := p.FormName()
		if (kind != "video" && kind != "cover") || paths[kind] != "" {
			p.Close()
			fail(w, domain.ErrInvalid)
			return
		}
		path, e := s.Media.Save(actor(r), kind, p)
		p.Close()
		if e != nil {
			fail(w, fmt.Errorf("%w: %s", domain.ErrInvalid, e))
			return
		}
		paths[kind] = path
		if !managed {
			respond(w, 503, map[string]any{"error": map[string]string{"code": "unavailable", "message": "媒体预算服务暂不可用，请稍后重试。"}})
			return
		}
		size, e := files.MediaSize(actor(r), path)
		if e == nil {
			e = s.Core.AdoptMedia(r.Context(), actor(r), path, size)
		}
		if e != nil {
			uploadFail(w, e)
			return
		}
	}
	if paths["video"] == "" {
		fail(w, fmt.Errorf("%w: video file required", domain.ErrInvalid))
		return
	}
	complete = true
	respond(w, 201, map[string]string{"media_path": paths["video"], "cover_path": paths["cover"]})
}
func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		MediaPath   string `json:"media_path"`
		CoverPath   string `json:"cover_path"`
		RequestID   string `json:"request_id"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	input := domain.Video{Title: in.Title, Description: in.Description, MediaPath: in.MediaPath, CoverPath: in.CoverPath}
	var v domain.Video
	var err error
	if in.RequestID != "" {
		v, err = s.Core.PublishVideoOnce(r.Context(), actor(r), input, in.RequestID)
	} else {
		v, err = s.Core.PublishVideo(r.Context(), actor(r), input)
	}
	if err != nil {
		fail(w, err)
		return
	}
	_ = s.Feed.Invalidate(r.Context(), v.ID)
	respond(w, 201, v)
}
func (s *Server) video(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	v, err := s.Repo.Video(r.Context(), vid)
	if err != nil {
		fail(w, err)
		return
	}
	if v.Status != "published" {
		fail(w, domain.ErrNotFound)
		return
	}
	respond(w, 200, v)
}
func (s *Server) deleteVideo(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err = s.Core.DeleteVideo(r.Context(), actor(r), vid); err != nil {
		fail(w, err)
		return
	}
	_ = s.Feed.Invalidate(r.Context(), vid)
	respond(w, 200, map[string]bool{"ok": true})
}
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
	rows, err := s.Repo.Comments(r.Context(), vid, c, n+1)
	if err != nil {
		fail(w, err)
		return
	}
	more := len(rows) > n
	if more {
		rows = rows[:n]
	}
	next := ""
	if more {
		last := rows[len(rows)-1]
		next = feed.EncodeCursor(domain.Cursor{Time: last.CreatedAt, ID: last.ID}, scope)
	}
	authorIDs := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if !seen[row.AuthorID] {
			seen[row.AuthorID] = true
			authorIDs = append(authorIDs, row.AuthorID)
		}
	}
	authors := map[int64]domain.User{}
	if len(authorIDs) > 0 {
		authors, err = s.Repo.Users(r.Context(), authorIDs)
		if err != nil {
			fail(w, err)
			return
		}
		for uid, author := range authors {
			author.PasswordHash = ""
			authors[uid] = author
		}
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
