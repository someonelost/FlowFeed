package httpapi

import (
	"net/http"
	"time"

	"flowfeed/internal/domain"
)

// QoS is anonymous bounded telemetry, not an authoritative behavior/heat event.
func (s *Server) playbackQoS(w http.ResponseWriter, r *http.Request) {
	if !s.allow(r, "playback-qos", 2, 30) {
		rateLimited(w)
		return
	}
	var in struct {
		Kind       string `json:"kind"`
		DurationMS int64  `json:"duration_ms"`
		Frames     uint64 `json:"frames"`
		Dropped    uint64 `json:"dropped_frames"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	valid := in.DurationMS >= 0 && in.DurationMS <= 300000 && in.Frames <= 10000000 && in.Dropped <= in.Frames
	switch in.Kind {
	case "startup", "stall":
		valid = valid && in.Frames == 0 && in.Dropped == 0
	case "quality":
		valid = valid && in.DurationMS == 0
	case "error":
		valid = valid && in.DurationMS == 0 && in.Frames == 0
	default:
		valid = false
	}
	if !valid {
		fail(w, domain.ErrInvalid)
		return
	}
	s.Metrics.ObservePlayback(in.Kind, time.Duration(in.DurationMS)*time.Millisecond, in.Frames, in.Dropped)
	respond(w, http.StatusAccepted, map[string]bool{"accepted": true})
}
