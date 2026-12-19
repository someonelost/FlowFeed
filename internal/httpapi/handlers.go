package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"strata/internal/domain"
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
	http.SetCookie(w, &http.Cookie{Name: "strata_session", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.SecureCookie, MaxAge: 7 * 24 * 3600})
	respond(w, 200, map[string]any{"token": t, "user": u})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie("strata_session"); err != nil && r.Header.Get("Authorization") == "" {
		fail(w, domain.ErrUnauthorized)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && r.Header.Get("Origin") == "" {
		fail(w, domain.ErrForbidden)
		return
	}
	if r.Header.Get("Authorization") != "" || r.Header.Get("X-Strata-User") != "" {
		if _, err := s.viewer(r); err != nil {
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
	u, count, err := s.Core.UserSummary(r.Context(), uid)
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
