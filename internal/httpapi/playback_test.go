package httpapi

import "testing"

func TestPlaybackQoSRejectsUnboundedOrContradictorySamples(t *testing.T) {
	_, h, _, _ := testServer(t)
	for _, body := range []string{`{"kind":"quality","frames":1,"dropped_frames":2}`, `{"kind":"startup","duration_ms":-1}`, `{"kind":"startup","duration_ms":300001}`, `{"kind":"error","frames":3}`, `{"kind":"user_17"}`, `{"kind":"quality","frames":10000001}`} {
		if w := request(h, "POST", "/api/v1/playback/qos", body, "", "http://example.com", false); w.Code != 400 {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	if w := request(h, "POST", "/api/v1/playback/qos", `{"kind":"startup","duration_ms":100}`, "", "http://example.com", false); w.Code != 202 {
		t.Fatalf("valid startup: %d", w.Code)
	}
}
