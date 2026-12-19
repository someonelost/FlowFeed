package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"strata/internal/core"
	"strata/internal/domain"
	"strata/internal/feed"
	"strata/internal/media"
	"strata/internal/platform"
	"strata/internal/realtime"
	"strata/web"
)

type Server struct {
	Repo           domain.APIStore
	Core           *core.Service
	Feed           *feed.Engine
	Media          media.Store
	Metrics        *platform.Metrics
	SecureCookie   bool
	PublicOrigin   string
	TrustedProxies []netip.Prefix
	StreamContext  context.Context
	Stream         *realtime.Hub
	Diagnostics    func(context.Context) platform.StatusReport
	mu             sync.Mutex
	limits         map[string]bucket
	limitsSweep    time.Time
}
type bucket struct {
	tokens float64
	at     time.Time
}
type principal struct {
	user  domain.User
	token string
}
type authKey struct{}

func (s *Server) Handler() http.Handler {
	if s.Metrics == nil {
		s.Metrics = &platform.Metrics{}
	}
	s.limits = make(map[string]bucket)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /statusz", s.status)
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := s.Repo.Ping(ctx); err != nil {
			respond(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		respond(w, 200, map[string]string{"status": "ready"})
	})
	mux.Handle("GET /metrics", s.Metrics)
	mux.HandleFunc("POST /api/v1/playback/qos", s.playbackQoS)
	s.registerUploadRoutes(mux)
	s.registerDiscoveryRoutes(mux)
	s.registerSocialRoutes(mux)
	s.registerAccountRoutes(mux)
	s.registerCommunityRoutes(mux)
	s.registerActivityRoutes(mux)
	mux.HandleFunc("GET /api/v1/videos/{id}/card", s.videoCard)
	mux.HandleFunc("POST /api/v1/auth/register", s.register)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.Handle("POST /api/v1/auth/logout", http.HandlerFunc(s.logout))
	mux.Handle("GET /api/v1/me", s.require(http.HandlerFunc(s.me)))
	mux.Handle("PATCH /api/v1/me", s.require(http.HandlerFunc(s.profile)))
	mux.HandleFunc("GET /api/v1/users/{id}", s.user)
	mux.Handle("PUT /api/v1/users/{id}/follow", s.require(http.HandlerFunc(s.follow)))
	mux.Handle("GET /api/v1/me/following", s.require(http.HandlerFunc(s.followingIDs)))
	mux.HandleFunc("GET /api/v1/feed", s.timeline)
	mux.HandleFunc("GET /api/v1/hot", s.hot)
	mux.HandleFunc("GET /api/v1/users/{id}/videos", s.author)
	mux.Handle("GET /api/v1/me/favorites", s.require(http.HandlerFunc(s.favorites)))
	mux.Handle("POST /api/v1/media", s.require(http.HandlerFunc(s.upload)))
	mux.Handle("POST /api/v1/videos", s.require(http.HandlerFunc(s.publish)))
	mux.HandleFunc("GET /api/v1/videos/{id}", s.video)
	mux.Handle("DELETE /api/v1/videos/{id}", s.require(http.HandlerFunc(s.deleteVideo)))
	mux.Handle("PUT /api/v1/videos/{id}/reactions/{kind}", s.require(http.HandlerFunc(s.react)))
	mux.Handle("GET /api/v1/reaction-commands/{command}", s.require(http.HandlerFunc(s.reactionCommand)))
	mux.HandleFunc("GET /api/v1/videos/{id}/comments", s.comments)
	mux.Handle("POST /api/v1/videos/{id}/comments", s.require(http.HandlerFunc(s.comment)))
	mux.Handle("DELETE /api/v1/comments/{id}", s.require(http.HandlerFunc(s.deleteComment)))
	mux.Handle("GET /api/v1/notifications", s.require(http.HandlerFunc(s.notifications)))
	mux.Handle("POST /api/v1/notifications/read", s.require(http.HandlerFunc(s.readNotifications)))
	mux.Handle("POST /api/v1/behaviors", s.require(http.HandlerFunc(s.behavior)))
	mux.HandleFunc("GET /media/", s.publicMedia)
	mux.Handle("GET /", web.Handler())
	return s.middleware(mux)
}

func (s *Server) publicMedia(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if len(r.URL.Path) > 160 {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	visible, err := s.Repo.PublicMedia(ctx, r.URL.Path)
	if err != nil {
		fail(w, err)
		return
	}
	if !visible {
		http.NotFound(w, r)
		return
	}
	s.Media.ServeHTTP(w, r)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var key [8]byte
		_, _ = rand.Read(key[:])
		requestID := hex.EncodeToString(key[:])
		w.Header().Set("X-Request-ID", requestID)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		rw := &statusWriter{ResponseWriter: w, status: 200}
		s.Metrics.Requests.Add(1)
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("request panic", "id", requestID, "panic", fmt.Sprint(rec))
				if !rw.wrote {
					respond(rw, 500, map[string]any{"error": map[string]string{"code": "internal", "message": internalMessage}})
				}
			}
			if rw.status >= 400 {
				s.Metrics.Errors.Add(1)
			}
			s.Metrics.ObserveHTTP(r.Pattern, rw.status, time.Since(start))
			slog.Info("http", "id", requestID, "method", r.Method, "path", r.URL.Path, "status", rw.status, "ms", time.Since(start).Milliseconds())
		}()
		if r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
			origin := r.Header.Get("Origin")
			expected := "http://" + r.Host
			if r.TLS != nil {
				expected = "https://" + r.Host
			}
			if s.PublicOrigin != "" {
				expected = s.PublicOrigin
			}
			if (origin != "" && origin != expected) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				fail(rw, domain.ErrForbidden)
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/") && r.URL.Path != "/api/v1/events" && r.URL.Path != "/api/v1/media" && !strings.HasPrefix(r.URL.Path, "/api/v1/upload") {
			budget := 12 * time.Second
			if r.Method == http.MethodGet {
				budget = 8 * time.Second
			}
			ctx, cancel := context.WithTimeout(r.Context(), budget)
			defer cancel()
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(rw, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(n int) {
	if w.wrote {
		return
	}
	w.status = n
	w.wrote = true
	w.ResponseWriter.WriteHeader(n)
}
func (w *statusWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(200)
	}
	return w.ResponseWriter.Write(p)
}
func (s *Server) allow(r *http.Request, key string, rate, burst float64) bool {
	if n := actor(r); n > 0 {
		return s.allowAccount(n, key, rate, burst)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if peer, err := netip.ParseAddr(host); err == nil {
		peer = peer.Unmap()
		host = peer.String()
		for _, prefix := range s.TrustedProxies {
			if !prefix.Contains(peer) {
				continue
			}
			if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
				if client, err := netip.ParseAddr(values[0]); err == nil && client.Zone() == "" && !client.IsUnspecified() {
					host = client.Unmap().String()
				}
			}
			break
		}
	}
	return s.take(key+":ip:"+host, rate, burst, time.Now())
}
func (s *Server) allowAccount(id int64, key string, rate, burst float64) bool {
	return s.take(key+":user:"+strconv.FormatInt(id, 10), rate, burst, time.Now())
}
func (s *Server) take(key string, rate, burst float64, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.limits[key]
	if !ok {
		if len(s.limits) >= 10000 && !now.Before(s.limitsSweep) {
			s.limitsSweep = now.Add(time.Minute)
			for k, old := range s.limits {
				if now.Sub(old.at) > 10*time.Minute {
					delete(s.limits, k)
				}
			}
		}
		if len(s.limits) >= 10000 {
			return false
		}
		b = bucket{tokens: burst, at: now}
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.at).Seconds()*rate)
	b.at = now
	allowed := b.tokens >= 1
	if allowed {
		b.tokens--
	}
	s.limits[key] = b
	return allowed
}
func token(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		if t, ok := strings.CutPrefix(h, "Bearer "); ok {
			return t
		}
		return ""
	}
	if c, err := r.Cookie("strata_session"); err == nil {
		return c.Value
	}
	return ""
}

var errSessionChanged = errors.New("session account changed")

// The browser may share a session cookie with a tab showing another account.
// This optional precondition can only reject a request, never establish identity.
func checkViewer(r *http.Request, id int64) error {
	if want := r.Header.Get("X-Strata-User"); want != "" && want != strconv.FormatInt(id, 10) {
		return errSessionChanged
	}
	return nil
}

func (s *Server) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t := token(r)
		u, err := s.Core.Authenticate(r.Context(), t)
		if err == nil {
			err = checkViewer(r, u.ID)
		}
		if err != nil {
			fail(w, err)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && r.Header.Get("Origin") == "" {
			fail(w, domain.ErrForbidden)
			return
		}
		key, rate, burst := "write", float64(10), float64(30)
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/v1/uploads/") && strings.Contains(r.URL.Path, "/parts/") {
			key, rate, burst = "upload-parts", 20, 40
		}
		r = r.WithContext(context.WithValue(r.Context(), authKey{}, principal{u, t}))
		if r.Method != "GET" && r.Method != "HEAD" && !s.allow(r, key, rate, burst) {
			respond(w, 429, map[string]any{"error": map[string]string{"code": "rate_limited", "message": rateLimitMessage}})
			return
		}
		next.ServeHTTP(w, r)
	})
}
func actor(r *http.Request) int64 { v, _ := r.Context().Value(authKey{}).(principal); return v.user.ID }

// A stale cookie becomes guest on public routes. Do not send an expiry
// cookie from a passive request: an old response could clear a fresh login.
func (s *Server) viewer(r *http.Request) (int64, error) {
	explicit := r.Header.Get("Authorization") != ""
	t := token(r)
	if t == "" && !explicit {
		return 0, nil
	}
	u, err := s.Core.Authenticate(r.Context(), t)
	if !explicit && errors.Is(err, domain.ErrUnauthorized) {
		return 0, nil
	}
	if err == nil {
		err = checkViewer(r, u.ID)
	}
	return u.ID, err
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || ct != "application/json" {
		return fmt.Errorf("%w: application/json required", domain.ErrInvalid)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%w: malformed JSON", domain.ErrInvalid)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%w: one JSON value required", domain.ErrInvalid)
	}
	return nil
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func rateLimited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	respond(w, 429, map[string]any{"error": map[string]string{"code": "rate_limited", "message": rateLimitMessage}})
}
func fail(w http.ResponseWriter, err error) {
	status, code, msg := 500, "internal", internalMessage
	switch {
	case errors.Is(err, errSessionChanged):
		status, code, msg = 409, "session_changed", "登录账号已切换，请确认当前账号后再操作。"
	case errors.Is(err, media.ErrUnplayable):
		status, code, msg = 400, "unplayable_video", "视频无法解码，请检查文件或重新导出 MP4、WebM 后再发布。"
	case errors.Is(err, media.ErrProbeUnavailable):
		w.Header().Set("Retry-After", "3")
		status, code, msg = 503, "video_probe_unavailable", "视频检测服务暂时不可用，请稍后重试。"
	case errors.Is(err, domain.ErrInvalidUsername):
		status, code, msg = 400, "invalid_input", "用户名须为 3～32 位，只能包含小写英文字母、数字或下划线。"
	case errors.Is(err, domain.ErrInvalid):
		status, code, msg = 400, "invalid_input", invalidMessage(err)
	case errors.Is(err, domain.ErrUnauthorized):
		status, code, msg = 401, "unauthorized", "登录状态无效或已过期，请重新登录。"
	case errors.Is(err, domain.ErrForbidden):
		status, code, msg = 403, "forbidden", "你没有权限执行此操作。"
	case errors.Is(err, domain.ErrNotFound):
		status, code, msg = 404, "not_found", "请求的内容不存在或已被删除。"
	case errors.Is(err, domain.ErrConflict):
		status, code, msg = 409, "conflict", "内容已存在或状态已发生变化，请刷新后重试。"
	case errors.Is(err, domain.ErrExpired):
		status, code, msg = 410, "expired_cursor", "列表快照已过期，请刷新后重新浏览。"
	}
	if status == 500 {
		slog.Error("api failure", "error", err)
	}
	respond(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
func id(r *http.Request) (int64, error) {
	n, e := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if e != nil || n < 1 {
		return 0, fmt.Errorf("%w: resource id", domain.ErrInvalid)
	}
	return n, nil
}
func limit(r *http.Request) (int, error) {
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			return 0, fmt.Errorf("%w: page limit", domain.ErrInvalid)
		}
		return n, nil
	}
	return 12, nil
}
