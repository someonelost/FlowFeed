package httpapi

import (
	"strings"
	"testing"
)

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

func TestRecommendationSample(t *testing.T) {
	_, h, _, _ := testServer(t)
	for body, want := range map[string]int{
		`{"kind":"recommendation","duration_ms":2500,"viewed":true,"interacted":true}`: 202,
		`{"kind":"recommendation","viewed":true}`:                                      400,
		`{"kind":"recommendation","viewed":true,"interacted":false,"video_id":1}`:      400,
		`{"kind":"startup","interacted":false}`:                                        400,
	} {
		if w := request(h, "POST", "/api/v1/playback/qos", body, "", "http://example.com", false); w.Code != want {
			t.Fatal(body, w.Code)
		}
	}
	body := request(h, "GET", "/metrics", "", "", "", false).Body.String()
	for _, metric := range []string{"strata_recommendation_views_total 1", "strata_recommendation_interactions_total 1", "strata_recommendation_watch_seconds_sum 2.5"} {
		if !strings.Contains(body, metric) {
			t.Fatal(metric)
		}
	}
}
