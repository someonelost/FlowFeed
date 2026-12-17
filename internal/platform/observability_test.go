package platform

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestObservabilityHistogramsAndPlaybackSamples(t *testing.T) {
	m := &Metrics{}
	m.ObserveHTTP("GET /api/v1/videos/{id}", 200, 1200*time.Millisecond)
	m.ObservePlayback("startup", 200*time.Millisecond, 0, 0)
	m.ObservePlayback("quality", 0, 120, 3)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	for _, want := range []string{
		`strata_http_duration_seconds_bucket{route="GET /api/v1/videos/{id}",status="2xx",le="1"} 0`,
		`strata_http_duration_seconds_bucket{route="GET /api/v1/videos/{id}",status="2xx",le="2.5"} 1`,
		`strata_playback_startup_seconds_sum 0.2`,
		`strata_playback_frames_total 120`,
		`strata_playback_dropped_frames_total 3`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestConcurrentObservabilityHasBoundedSeriesAndAccurateCounts(t *testing.T) {
	m := &Metrics{}
	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for n := 0; n < 100; n++ {
				m.ObserveHTTP("GET /api/v1/feed", 200, time.Millisecond)
			}
		}()
	}
	group.Wait()
	m.timingMu.Lock()
	count := m.httpTiming[requestLabel{"GET /api/v1/feed", "2xx"}].Count
	m.timingMu.Unlock()
	if count != 2000 {
		t.Fatalf("observed %d", count)
	}
}

func TestCompletionAgeAndRecommendationDenominators(t *testing.T) {
	m := &Metrics{}
	end := time.UnixMilli(10000)
	m.ObserveTaskCompletion("video.published", 7500, end)
	m.ObserveTaskCompletion("reaction.requested", 9000, end)
	m.ObserveTaskCompletion("reaction.requested", 10001, end)
	m.ObserveTaskCompletion("unbounded", 9000, end)
	m.ObserveRecommendation(0, false, false)
	m.ObserveRecommendation(3*time.Second, true, true)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	for _, want := range []string{
		`strata_task_completion_age_seconds_sum{task="fanout_batch"} 2.5`,
		`strata_task_completion_age_seconds_count{task="reaction"} 1`,
		`strata_recommendation_watch_seconds_count 2`,
		`strata_recommendation_watch_seconds_sum 3`,
		`strata_recommendation_views_total 1`,
		`strata_recommendation_interactions_total 1`,
	} {
		if !strings.Contains(w.Body.String(), want+"\n") {
			t.Error("missing", want)
		}
	}
	if strings.Contains(w.Body.String(), "unbounded") {
		t.Error("unexpected task label")
	}
}
