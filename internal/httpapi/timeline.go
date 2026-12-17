package httpapi

import (
	"net/http"

	"strata/internal/domain"
)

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
