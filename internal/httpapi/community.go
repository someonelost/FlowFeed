package httpapi

import (
	"fmt"
	"net/http"
	"net/url"

	"flowfeed/internal/domain"
)

func (s *Server) registerCommunityRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/users/{id}/profile", s.communityProfile)
	mux.HandleFunc("GET /api/v1/users/{id}/following", s.communityFollowing)
	mux.HandleFunc("GET /api/v1/users/{id}/followers", s.communityFollowers)
}

func (s *Server) communityViewer(r *http.Request) (int64, error) {
	_, cookieErr := r.Cookie("flowfeed_session")
	if t := token(r); t != "" || cookieErr == nil || r.Header.Get("Authorization") != "" {
		u, err := s.Core.Authenticate(r.Context(), t)
		return u.ID, err
	}
	return 0, nil
}

func (s *Server) communityProfile(w http.ResponseWriter, r *http.Request) {
	target, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	viewer, err := s.communityViewer(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.Core.PublicProfile(r.Context(), target, viewer)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, p)
}

func (s *Server) communityFollowing(w http.ResponseWriter, r *http.Request) {
	s.communityConnections(w, r, "following")
}

func (s *Server) communityFollowers(w http.ResponseWriter, r *http.Request) {
	s.communityConnections(w, r, "followers")
}

func (s *Server) communityConnections(w http.ResponseWriter, r *http.Request, kind string) {
	target, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		fail(w, domain.ErrInvalid)
		return
	}
	for key, values := range query {
		if (key != "cursor" && key != "limit") || len(values) != 1 || values[0] == "" {
			fail(w, fmt.Errorf("%w: page parameter", domain.ErrInvalid))
			return
		}
	}
	n, err := limit(r)
	if err != nil {
		fail(w, err)
		return
	}
	viewer, err := s.communityViewer(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.Core.Connections(r.Context(), target, viewer, kind, r.URL.Query().Get("cursor"), n)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, p)
}
