package httpapi

import (
	"net/http"

	"flowfeed/internal/platform"
)

// status is an informational, cached component report. HTTP 200 means that the
// report was produced; /readyz remains the live SQL admission check.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Diagnostics == nil {
		respond(w, http.StatusOK, platform.NewStatusReporter(platform.StatusProbes{}).Report(r.Context()))
		return
	}
	respond(w, http.StatusOK, s.Diagnostics(r.Context()))
}
