package httpapi

import "net/http"

func (s *Server) videoCard(w http.ResponseWriter, r *http.Request) {
	videoID, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	viewer, err := s.communityViewer(r)
	if err != nil {
		fail(w, err)
		return
	}
	card, err := s.Feed.Detail(r.Context(), viewer, videoID)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, card)
}
