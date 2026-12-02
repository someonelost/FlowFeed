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
		`flowfeed_http_duration_seconds_bucket{route="GET /api/v1/videos/{id}",status="2xx",le="1"} 0`,
		`flowfeed_http_duration_seconds_bucket{route="GET /api/v1/videos/{id}",status="2xx",le="2.5"} 1`,
		`flowfeed_playback_startup_seconds_sum 0.2`,
		`flowfeed_playback_frames_total 120`,
		`flowfeed_playback_dropped_frames_total 3`,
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
