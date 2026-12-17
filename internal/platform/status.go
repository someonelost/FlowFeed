package platform

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// DependencyObservation contains availability and sampling times, never raw
// connection errors or endpoint addresses. Times are UTC Unix seconds.
type DependencyObservation struct {
	Enabled, OK            bool
	CheckedAt, LastSuccess int64
	Consumers, Pending     *int64
}

// BacklogObservation retains the last good values after a failed collection.
// OK describes the most recent attempt, rather than the retained values.
type BacklogObservation struct {
	Enabled, OK                   bool
	CheckedAt, LastSuccess        int64
	Pending, Terminal             int64
	OldestSeconds, CommandSeconds float64
}

type ComponentState string

const (
	ComponentUp          ComponentState = "up"
	ComponentDegraded    ComponentState = "degraded"
	ComponentUnavailable ComponentState = "unavailable"
	ComponentUnknown     ComponentState = "unknown"
)

type ComponentStatus struct {
	Status         ComponentState `json:"status"`
	Reason         string         `json:"reason"`
	CheckedAt      int64          `json:"checked_at,omitempty"`
	LastSuccess    int64          `json:"last_success,omitempty"`
	Consumers      *int64         `json:"consumers,omitempty"`
	CommandSeconds *float64       `json:"oldest_command_seconds,omitempty"`
	Pending        *int64         `json:"pending,omitempty"`
	Terminal       *int64         `json:"terminal,omitempty"`
	OldestSeconds  *float64       `json:"oldest_seconds,omitempty"`
}

type StatusReport struct {
	Scope        string                     `json:"scope"`
	Status       ComponentState             `json:"status"`
	GeneratedAt  int64                      `json:"generated_at"`
	Components   map[string]ComponentStatus `json:"components"`
	Capabilities map[string]ComponentState  `json:"capabilities"`
}

// StatusProbes are application-owned dependencies. SQL and Redis must honor
// cancellation; all snapshot callbacks must be in-memory, non-blocking reads.
// A nil source is explicitly unknown. A media callback reports the write gate,
// not a filesystem capacity or end-to-end upload check.
type StatusProbes struct {
	SQL, Redis        func(context.Context) error
	Dependencies      func() map[string]DependencyObservation
	Backlog           func() BacklogObservation
	MediaWritesPaused func() bool
}

// StatusReporter refreshes the two small online probes in the background.
// Report performs no network operations, COUNT queries, or broker connections.
type StatusReporter struct {
	probes       StatusProbes
	now          func() time.Time
	interval     time.Duration
	probeTimeout time.Duration
	staleAfter   time.Duration
	mu           sync.RWMutex
	online       map[string]DependencyObservation
	running      atomic.Bool
	refreshing   atomic.Bool
}

func NewStatusReporter(probes StatusProbes) *StatusReporter {
	return &StatusReporter{
		probes: probes, now: time.Now, interval: 5 * time.Second,
		probeTimeout: 500 * time.Millisecond, staleAfter: 90 * time.Second,
		online: map[string]DependencyObservation{
			"mysql": {Enabled: probes.SQL != nil}, "redis": {Enabled: probes.Redis != nil},
		},
	}
}

// Run is safe to accidentally start twice; only one sampler runs at a time.
func (r *StatusReporter) Run(ctx context.Context) {
	if !r.running.CompareAndSwap(false, true) {
		return
	}
	defer r.running.Store(false)
	r.Refresh(ctx)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Refresh(ctx)
		}
	}
}

// Refresh can prime a report before serving. It does not wait for a duplicate
// refresh, and cancellation reaches both bounded probes.
func (r *StatusReporter) Refresh(ctx context.Context) {
	if ctx.Err() != nil || !r.refreshing.CompareAndSwap(false, true) {
		return
	}
	defer r.refreshing.Store(false)
	ctx, cancel := context.WithTimeout(ctx, r.probeTimeout)
	defer cancel()
	var workers sync.WaitGroup
	for _, check := range []struct {
		name string
		ping func(context.Context) error
	}{{"mysql", r.probes.SQL}, {"redis", r.probes.Redis}} {
		if check.ping == nil {
			continue
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			err := check.ping(ctx)
			now := r.now().Unix()
			r.mu.Lock()
			previous := r.online[check.name]
			previous.Enabled, previous.OK, previous.CheckedAt = true, err == nil && ctx.Err() == nil, now
			if previous.OK {
				previous.LastSuccess = now
			}
			r.online[check.name] = previous
			r.mu.Unlock()
		}()
	}
	workers.Wait()
}

func (r *StatusReporter) component(sample DependencyObservation, now int64) ComponentStatus {
	result := ComponentStatus{Status: ComponentUnknown, Reason: "not_configured"}
	if !sample.Enabled {
		return result
	}
	result.Consumers, result.Pending = sample.Consumers, sample.Pending
	result.CheckedAt, result.LastSuccess = sample.CheckedAt, sample.LastSuccess
	if sample.CheckedAt <= 0 {
		result.Reason = "not_sampled"
		return result
	}
	if sample.CheckedAt > now+1 || sample.LastSuccess > sample.CheckedAt || (sample.OK && sample.LastSuccess <= 0) {
		result.Reason = "invalid_sample"
		return result
	}
	if now-sample.CheckedAt > int64(r.staleAfter/time.Second) {
		result.Reason = "sample_stale"
		return result
	}
	result.Status, result.Reason = ComponentUnavailable, "probe_failed"
	if sample.OK {
		result.Status, result.Reason = ComponentUp, "sample_ok"
		if sample.Consumers != nil && *sample.Consumers == 0 {
			result.Status, result.Reason = ComponentDegraded, "no_consumers"
		}
	}
	return result
}

func (r *StatusReporter) Report(_ context.Context) StatusReport {
	now := r.now().Unix()
	r.mu.RLock()
	sqlSample, redisSample := r.online["mysql"], r.online["redis"]
	r.mu.RUnlock()
	dependencies := map[string]DependencyObservation{}
	if r.probes.Dependencies != nil {
		dependencies = r.probes.Dependencies()
	}
	components := map[string]ComponentStatus{
		"mysql": r.component(sqlSample, now), "redis": r.component(redisSample, now),
		"rabbitmq": r.component(dependencies["rabbitmq"], now), "kafka": r.component(dependencies["kafka"], now),
		"media":  {Status: ComponentUnknown, Reason: "not_configured"},
		"outbox": {Status: ComponentUnknown, Reason: "not_configured"},
	}
	if r.probes.MediaWritesPaused != nil {
		media := ComponentStatus{Status: ComponentUp, Reason: "write_gate_open", CheckedAt: now}
		if r.probes.MediaWritesPaused() {
			media.Status, media.Reason = ComponentUnavailable, "writes_paused"
		}
		components["media"] = media
	}
	commandDelayed := false
	if r.probes.Backlog != nil {
		backlog := r.probes.Backlog()
		status := r.component(DependencyObservation{Enabled: backlog.Enabled, OK: backlog.OK, CheckedAt: backlog.CheckedAt, LastSuccess: backlog.LastSuccess}, now)
		if backlog.Enabled && backlog.LastSuccess > 0 && backlog.CommandSeconds >= 0 && !math.IsInf(backlog.CommandSeconds, 0) && backlog.Pending >= 0 && backlog.Terminal >= 0 && backlog.OldestSeconds >= 0 && !math.IsNaN(backlog.OldestSeconds) && !math.IsInf(backlog.OldestSeconds, 0) {
			status.CommandSeconds = &backlog.CommandSeconds
			status.Pending, status.Terminal, status.OldestSeconds = &backlog.Pending, &backlog.Terminal, &backlog.OldestSeconds
			// A delivery failure can take precedence in the displayed reason,
			// but it must not hide a simultaneous delay in task consumption.
			commandDelayed = status.Status == ComponentUp && backlog.CommandSeconds > 30
			if status.Status == ComponentUp && (backlog.Terminal > 0 || backlog.OldestSeconds > 60) {
				status.Status, status.Reason = ComponentDegraded, "delivery_delayed"
			} else if commandDelayed {
				status.Status, status.Reason = ComponentDegraded, "command_delayed"
			}
		} else if status.Status == ComponentUp {
			status.Status, status.Reason = ComponentUnknown, "invalid_sample"
		}
		components["outbox"] = status
	}
	capabilities := map[string]ComponentState{
		"online_requests":             components["mysql"].Status,
		"reliable_command_acceptance": components["mysql"].Status,
		"cached_reads":                components["mysql"].Status,
		"async_delivery":              components["mysql"].Status,
		"media_uploads":               components["mysql"].Status,
		"realtime_wakeup":             components["mysql"].Status,
	}
	if components["mysql"].Status == ComponentUp {
		if components["redis"].Status != ComponentUp {
			capabilities["cached_reads"], capabilities["realtime_wakeup"] = ComponentDegraded, ComponentDegraded
		}
		capabilities["media_uploads"] = components["media"].Status
		capabilities["async_delivery"] = ComponentUp
		for _, name := range []string{"rabbitmq", "kafka", "outbox"} {
			switch components[name].Status {
			case ComponentUnavailable, ComponentDegraded:
				capabilities["async_delivery"] = ComponentDegraded
			case ComponentUnknown:
				if capabilities["async_delivery"] == ComponentUp {
					capabilities["async_delivery"] = ComponentUnknown
				}
			}
		}
	}
	capabilities["task_consumption"] = components["rabbitmq"].Status
	if components["mysql"].Status != ComponentUp {
		capabilities["task_consumption"] = components["mysql"].Status
	} else if commandDelayed && components["rabbitmq"].Status != ComponentUnavailable {
		capabilities["task_consumption"] = ComponentDegraded
	}
	status := components["mysql"].Status
	if status == ComponentUp {
		for _, component := range components {
			if component.Status != ComponentUp {
				status = ComponentDegraded
				break
			}
		}
	}
	return StatusReport{Scope: "api", Status: status, GeneratedAt: now, Components: components, Capabilities: capabilities}
}
