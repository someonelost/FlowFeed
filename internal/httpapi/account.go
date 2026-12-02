package httpapi

import (
	"errors"
	"net/http"

	"flowfeed/internal/domain"
)

func (s *Server) registerAccountRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/me/password", s.require(http.HandlerFunc(s.changePassword)))
	mux.Handle("GET /api/v1/me/sessions", s.require(http.HandlerFunc(s.accountSessions)))
	mux.Handle("POST /api/v1/me/sessions/revoke-others", s.require(http.HandlerFunc(s.revokeOtherSessions)))
	mux.Handle("POST /api/v1/me/sessions/revoke-all", s.require(http.HandlerFunc(s.revokeAllSessions)))
}

func accountFail(w http.ResponseWriter, err error) {
	if errors.Is(err, domain.ErrCurrentPassword) {
		respond(w, 400, map[string]any{"error": map[string]string{"code": "current_password_invalid", "message": "当前密码不正确，请重新输入。"}})
		return
	}
	if errors.Is(err, domain.ErrAccountUnavailable) {
		respond(w, 503, map[string]any{"error": map[string]string{"code": "account_unavailable", "message": "账号安全服务暂不可用，请稍后重试。"}})
		return
	}
	if errors.Is(err, domain.ErrPasswordUnchanged) {
		respond(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": "新密码不能与当前密码相同。"}})
		return
	}
	fail(w, err)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: "flowfeed_session", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.SecureCookie, MaxAge: -1})
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	if !s.allow(r, "password", 0.05, 5) {
		rateLimited(w)
		return
	}
	var input struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decode(w, r, &input); err != nil {
		fail(w, err)
		return
	}
	if err := s.Core.ChangePassword(r.Context(), actor(r), input.OldPassword, input.NewPassword); err != nil {
		accountFail(w, err)
		return
	}
	s.clearSessionCookie(w)
	respond(w, 200, map[string]any{"ok": true, "message": "密码已修改，所有登录会话已退出，请重新登录。"})
}

func (s *Server) accountSessions(w http.ResponseWriter, r *http.Request) {
	items, err := s.Core.AccountSessions(r.Context(), actor(r), token(r))
	if err != nil {
		accountFail(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": items, "max_sessions": 20})
}

func (s *Server) revokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	if err := s.Core.RevokeAccountSessions(r.Context(), actor(r), token(r), true); err != nil {
		accountFail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}

func (s *Server) revokeAllSessions(w http.ResponseWriter, r *http.Request) {
	if err := s.Core.RevokeAccountSessions(r.Context(), actor(r), token(r), false); err != nil {
		accountFail(w, err)
		return
	}
	s.clearSessionCookie(w)
	respond(w, 200, map[string]bool{"ok": true})
}
