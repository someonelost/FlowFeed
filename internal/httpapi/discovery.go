package httpapi

import (
	"errors"
	"net/http"
	"net/url"

	"flowfeed/internal/domain"
)

func (s *Server) registerDiscoveryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/recommendations", s.recommendations)
	mux.HandleFunc("GET /api/v1/search", s.search)
}
func discoveryQuery(r *http.Request, allowed ...string) bool {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false
	}
	for key, values := range query {
		found := false
		for _, name := range allowed {
			if key == name {
				found = true
				break
			}
		}
		if !found || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}
func (s *Server) recommendations(w http.ResponseWriter, r *http.Request) {
	if !discoveryQuery(r, "cursor", "limit") {
		fail(w, domain.ErrInvalid)
		return
	}
	if !s.allow(r, "recommendations-entry", 30, 150) {
		rateLimited(w)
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
	if !s.allowDiscovery(r, viewer, "recommendations", 2, 15) {
		rateLimited(w)
		return
	}
	page, err := s.Feed.Recommendations(r.Context(), viewer, r.URL.Query().Get("cursor"), n)
	if errors.Is(err, domain.ErrExpired) {
		respond(w, 410, map[string]any{"error": map[string]string{"code": "expired_cursor", "message": "推荐列表已过期，请刷新后继续浏览。"}})
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, page)
}
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	if !discoveryQuery(r, "q", "cursor", "limit") {
		fail(w, domain.ErrInvalid)
		return
	}
	if !s.allow(r, "search-entry", 30, 150) {
		rateLimited(w)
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
	if !s.allowDiscovery(r, viewer, "search", 1, 10) {
		rateLimited(w)
		return
	}
	page, err := s.Feed.Search(r.Context(), viewer, r.URL.Query().Get("q"), r.URL.Query().Get("cursor"), n)
	if errors.Is(err, domain.ErrInvalid) {
		respond(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": "搜索内容须为 1～80 个字符，翻页时请保持搜索词不变。"}})
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, page)
}

func (s *Server) allowDiscovery(r *http.Request, viewer int64, key string, rate, burst float64) bool {
	if viewer > 0 {
		return s.allowAccount(viewer, key, rate, burst)
	}
	return s.allow(r, key, rate, burst)
}
