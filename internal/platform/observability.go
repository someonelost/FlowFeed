package platform

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"
)

var latencyBounds = [...]int64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000}

type distribution struct {
	Count   uint64
	Nanos   uint64
	Buckets [len(latencyBounds)]uint64
}

func (d *distribution) observe(duration time.Duration) {
	if duration < 0 {
		duration = 0
	}
	d.Count++
	d.Nanos += uint64(duration)
	for i, bound := range latencyBounds {
		if duration <= time.Duration(bound)*time.Millisecond {
			d.Buckets[i]++
		}
	}
}

type requestLabel struct{ Route, Status string }

// Route labels come from ServeMux patterns, never URLs, IDs, or query strings.
func (m *Metrics) ObserveHTTP(pattern string, status int, elapsed time.Duration) {
	if pattern == "" {
		pattern = "unmatched"
	}
	label := requestLabel{pattern, strconv.Itoa(status/100) + "xx"}
	m.timingMu.Lock()
	defer m.timingMu.Unlock()
	if m.httpTiming == nil {
		m.httpTiming = make(map[requestLabel]*distribution)
	}
	if _, exists := m.httpTiming[label]; !exists && len(m.httpTiming) >= 128 {
		label.Route = "other"
	}
	if m.httpTiming[label] == nil {
		m.httpTiming[label] = &distribution{}
	}
	m.httpTiming[label].observe(elapsed)
}

func (m *Metrics) ObservePlayback(kind string, duration time.Duration, frames, dropped uint64) {
	m.timingMu.Lock()
	defer m.timingMu.Unlock()
	switch kind {
	case "startup":
		m.startup.observe(duration)
	case "stall":
		m.stall.observe(duration)
	case "error":
		m.playbackErrors++
	case "quality":
		m.frames += frames
		m.dropped += dropped
	}
}

func (m *Metrics) ObserveRecommendation(watched time.Duration, viewed, interacted bool) {
	m.timingMu.Lock()
	defer m.timingMu.Unlock()
	m.recommendedWatch.observe(watched)
	if viewed {
		m.recommendViews++
	}
	if interacted {
		m.recommendInteractions++
	}
}

// ObserveTaskCompletion samples successful deliveries, including redeliveries.
// Each fanout batch retains the publication timestamp of the root event.
func (m *Metrics) ObserveTaskCompletion(kind string, occurredMS int64, now time.Time) {
	if occurredMS <= 0 || occurredMS > now.UnixMilli() {
		return
	}
	age := now.Sub(time.UnixMilli(occurredMS))
	m.timingMu.Lock()
	defer m.timingMu.Unlock()
	switch kind {
	case "reaction.requested":
		m.reactionAge.observe(age)
	case "video.published":
		m.fanoutAge.observe(age)
	}
}

func histogram(w io.Writer, name, labels string, d distribution) {
	for i, bound := range latencyBounds {
		fmt.Fprintf(w, "%s_bucket{%sle=%q} %d\n", name, labels, strconv.FormatFloat(float64(bound)/1000, 'f', -1, 64), d.Buckets[i])
	}
	fmt.Fprintf(w, "%s_bucket{%sle=\"+Inf\"} %d\n", name, labels, d.Count)
	plain := ""
	if labels != "" {
		plain = "{" + labels[:len(labels)-1] + "}"
	}
	fmt.Fprintf(w, "%s_sum%s %g\n%s_count%s %d\n", name, plain, float64(d.Nanos)/float64(time.Second), name, plain, d.Count)
}

func (m *Metrics) writeObservability(w io.Writer) {
	writable := 1
	if m.MediaWritesDisabled.Load() {
		writable = 0
	}
	fmt.Fprintf(w, "# TYPE strata_media_writes_available gauge\nstrata_media_writes_available %d\n", writable)
	fmt.Fprintf(w, "# TYPE strata_sse_active gauge\nstrata_sse_active %d\n# TYPE strata_sse_closed_total counter\nstrata_sse_closed_total %d\n", m.StreamsActive.Load(), m.StreamsClosed.Load())
	type timing struct {
		Label        requestLabel
		Distribution distribution
	}
	m.timingMu.Lock()
	rows := make([]timing, 0, len(m.httpTiming))
	for label, value := range m.httpTiming {
		rows = append(rows, timing{label, *value})
	}
	reaction, fanout := m.reactionAge, m.fanoutAge
	watched, views, interactions := m.recommendedWatch, m.recommendViews, m.recommendInteractions
	startup, stall, frames, dropped, failures := m.startup, m.stall, m.frames, m.dropped, m.playbackErrors
	m.timingMu.Unlock()
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Label.Route == rows[j].Label.Route {
			return rows[i].Label.Status < rows[j].Label.Status
		}
		return rows[i].Label.Route < rows[j].Label.Route
	})
	fmt.Fprintln(w, "# TYPE strata_http_duration_seconds histogram")
	for _, row := range rows {
		histogram(w, "strata_http_duration_seconds", "route="+strconv.Quote(row.Label.Route)+",status="+strconv.Quote(row.Label.Status)+",", row.Distribution)
	}
	if reaction.Count+fanout.Count > 0 {
		fmt.Fprintln(w, "# TYPE strata_task_completion_age_seconds histogram")
		histogram(w, "strata_task_completion_age_seconds", `task="reaction",`, reaction)
		histogram(w, "strata_task_completion_age_seconds", `task="fanout_batch",`, fanout)
	}
	fmt.Fprintln(w, "# TYPE strata_recommendation_watch_seconds histogram")
	histogram(w, "strata_recommendation_watch_seconds", "", watched)
	fmt.Fprintf(w, "# TYPE strata_recommendation_views_total counter\nstrata_recommendation_views_total %d\n# TYPE strata_recommendation_interactions_total counter\nstrata_recommendation_interactions_total %d\n", views, interactions)
	fmt.Fprintln(w, "# TYPE strata_playback_startup_seconds histogram")
	histogram(w, "strata_playback_startup_seconds", "", startup)
	fmt.Fprintln(w, "# TYPE strata_playback_stall_seconds histogram")
	histogram(w, "strata_playback_stall_seconds", "", stall)
	fmt.Fprintf(w, "# TYPE strata_playback_errors_total counter\nstrata_playback_errors_total %d\n# TYPE strata_playback_frames_total counter\nstrata_playback_frames_total %d\n# TYPE strata_playback_dropped_frames_total counter\nstrata_playback_dropped_frames_total %d\n", failures, frames, dropped)
	if m.backlogEnabled.Load() {
		fmt.Fprintf(w, "# TYPE strata_reaction_oldest_pending_seconds gauge\nstrata_reaction_oldest_pending_seconds %g\n", float64(m.commandMillis.Load())/1000)
		fmt.Fprintf(w, "# TYPE strata_outbox_pending gauge\nstrata_outbox_pending %d\n# TYPE strata_outbox_terminal gauge\nstrata_outbox_terminal %d\n# TYPE strata_outbox_oldest_seconds gauge\nstrata_outbox_oldest_seconds %g\n# TYPE strata_backlog_last_success_seconds gauge\nstrata_backlog_last_success_seconds %d\n# TYPE strata_backlog_errors_total counter\nstrata_backlog_errors_total %d\n", m.pending.Load(), m.terminal.Load(), float64(m.oldestMillis.Load())/1000, m.backlogSuccess.Load(), m.backlogErrors.Load())
		ok := 0
		if m.backlogOK.Load() {
			ok = 1
		}
		fmt.Fprintf(w, "# TYPE strata_backlog_sample_ok gauge\nstrata_backlog_sample_ok %d\n# TYPE strata_backlog_checked_seconds gauge\nstrata_backlog_checked_seconds %d\n", ok, m.backlogChecked.Load())
	}
}

// Backlog is sampled once per API process rather than issuing SQL per scrape.
// Transient failures retain the last sample and expose its age/error counter.
func TrackBacklog(ctx context.Context, db *sql.DB, metrics *Metrics) {
	metrics.backlogEnabled.Store(true)
	refresh := func() {
		ok := false
		defer func() { metrics.backlogChecked.Store(time.Now().Unix()); metrics.backlogOK.Store(ok) }()
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var pending, terminal, oldest int64
		if err := db.QueryRowContext(read, `SELECT COUNT(*),COALESCE(MIN(created_at),0) FROM outbox WHERE terminal=FALSE AND delivered_at IS NULL`).Scan(&pending, &oldest); err != nil {
			metrics.backlogErrors.Add(1)
			return
		}
		if err := db.QueryRowContext(read, `SELECT COUNT(*) FROM outbox WHERE terminal=TRUE AND delivered_at IS NULL`).Scan(&terminal); err != nil {
			metrics.backlogErrors.Add(1)
			return
		}
		age := int64(0)
		if oldest > 0 {
			age = max(0, time.Now().UnixMilli()-oldest)
		}
		var command int64
		if err := db.QueryRowContext(read, "SELECT COALESCE(MIN(requested_at),0) FROM reaction_commands WHERE status='pending'").Scan(&command); err != nil {
			metrics.backlogErrors.Add(1)
			return
		}
		if command > 0 {
			command = max(0, time.Now().UnixMilli()-command)
		}
		metrics.commandMillis.Store(command)
		metrics.pending.Store(pending)
		metrics.terminal.Store(terminal)
		metrics.oldestMillis.Store(age)
		metrics.backlogSuccess.Store(time.Now().Unix())
		ok = true
	}
	refresh()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}
