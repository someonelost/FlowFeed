package platform

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

type dispatchLabel struct{ Target, Operation, Outcome string }
type cacheLabel struct{ Category, Operation, Outcome string }
type sourceLabel struct{ Category, Outcome string }
type brokerSample struct {
	enabled, ok      bool
	checked, success int64
	errors           uint64
}
type diagnosticMetrics struct {
	mu                                      sync.Mutex
	dbStats                                 func() sql.DBStats
	dispatch                                map[dispatchLabel]distribution
	inflight                                [2]int64
	cache                                   map[cacheLabel]uint64
	sources                                 map[sourceLabel]distribution
	rabbit, kafka                           brokerSample
	rabbitQueues                            [3]queueDepth
	kafkaLag, kafkaMissing, kafkaPartitions int64
}

// SetDBStats reads only the driver's local pool counters; it does not ping SQL.
func (m *Metrics) SetDBStats(provider func() sql.DBStats) {
	m.diagnostics.mu.Lock()
	defer m.diagnostics.mu.Unlock()
	m.diagnostics.dbStats = provider
}

// EnableDispatch initializes this process's finite operation counters to their
// actual starting value. Unknown broker depth/lag gauges are not initialized.
func (m *Metrics) EnableDispatch() {
	d := &m.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dispatch == nil {
		d.dispatch = map[dispatchLabel]distribution{}
	}
	for _, target := range []string{"rabbit", "kafka"} {
		for operation, outcomes := range map[string][]string{"claim": {"ok", "empty", "error"}, "publish": {"ok", "error"}, "ack": {"ok", "error"}, "retry": {"ok", "error"}} {
			for _, outcome := range outcomes {
				label := dispatchLabel{target, operation, outcome}
				if _, found := d.dispatch[label]; !found {
					d.dispatch[label] = distribution{}
				}
			}
		}
	}
}

func (m *Metrics) ObserveDispatch(target, operation, outcome string, elapsed time.Duration) {
	index := 0
	if target == "kafka" {
		index = 1
	} else if target != "rabbit" {
		return
	}
	if operation != "claim" && operation != "publish" && operation != "ack" && operation != "retry" {
		return
	}
	if outcome != "ok" && outcome != "error" && !(outcome == "empty" && operation == "claim") && !(outcome == "started" && operation == "publish") {
		return
	}
	d := &m.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dispatch == nil {
		d.dispatch = map[dispatchLabel]distribution{}
	}
	if outcome == "started" {
		d.inflight[index]++
		return
	}
	if operation == "publish" && d.inflight[index] > 0 {
		d.inflight[index]--
	}
	label := dispatchLabel{target, operation, outcome}
	value := d.dispatch[label]
	value.observe(elapsed)
	d.dispatch[label] = value
}

func cacheCategory(category string) bool {
	switch category {
	case "index", "author", "count", "hot_active", "hot_snapshot", "recommendation", "projection", "other":
		return true
	}
	return false
}

func (m *Metrics) ObserveCache(category, operation, outcome string, count int) {
	if !cacheCategory(category) || count <= 0 {
		return
	}
	if operation != "get" && operation != "set" && operation != "delete" && operation != "projection" {
		return
	}
	if outcome != "error" && !(operation != "get" && outcome == "ok") && !(operation == "get" && (outcome == "hit" || outcome == "miss")) && !(operation == "projection" && outcome == "miss") {
		return
	}
	d := &m.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cache == nil {
		d.cache = map[cacheLabel]uint64{}
	}
	outcomes := []string{"ok", "error"}
	if operation == "get" {
		outcomes = []string{"hit", "miss", "error"}
	} else if operation == "projection" {
		outcomes = []string{"ok", "miss", "error"}
	}
	for _, possible := range outcomes {
		label := cacheLabel{category, operation, possible}
		if _, found := d.cache[label]; !found {
			d.cache[label] = 0
		}
	}
	d.cache[cacheLabel{category, operation, outcome}] += uint64(count)
}

// ObserveSourceRead records actual coalesced Feed source batches, not one SQL
// query per missed key. It intentionally does not claim to count all SQL calls.
func (m *Metrics) ObserveSourceRead(category string, elapsed time.Duration, err error) {
	switch category {
	case "index", "author", "count", "content", "reactions", "hot_rebuild", "recommendation", "search":
	default:
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	if errors.Is(err, context.Canceled) {
		outcome = "cancelled"
	} else if errors.Is(err, context.DeadlineExceeded) {
		outcome = "timeout"
	}
	d := &m.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sources == nil {
		d.sources = map[sourceLabel]distribution{}
	}
	label := sourceLabel{category, outcome}
	value := d.sources[label]
	value.observe(elapsed)
	d.sources[label] = value
}

func (m *Metrics) BacklogStatus() BacklogObservation {
	return BacklogObservation{Enabled: m.backlogEnabled.Load(), OK: m.backlogOK.Load(), CheckedAt: m.backlogChecked.Load(), LastSuccess: m.backlogSuccess.Load(), Pending: m.pending.Load(), Terminal: m.terminal.Load(), OldestSeconds: float64(m.oldestMillis.Load()) / 1000, CommandSeconds: float64(m.commandMillis.Load()) / 1000}
}

func (m *Metrics) DependencySamples() map[string]DependencyObservation {
	d := &m.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	result := map[string]DependencyObservation{}
	for name, sample := range map[string]brokerSample{"rabbitmq": d.rabbit, "kafka": d.kafka} {
		if sample.enabled {
			obs := DependencyObservation{Enabled: true, OK: sample.ok, CheckedAt: sample.checked, LastSuccess: sample.success}
			if sample.success > 0 {
				if name == "rabbitmq" {
					work := d.rabbitQueues[0]
					pending := work.Ready + work.Unacked + d.rabbitQueues[1].Ready
					obs.Consumers, obs.Pending = &work.Consumers, &pending
				} else {
					lag := d.kafkaLag
					obs.Pending = &lag
				}
			}
			result[name] = obs
		}
	}
	return result
}

func (m *Metrics) writeDiagnostics(w io.Writer) {
	d := &m.diagnostics
	d.mu.Lock()
	provider := d.dbStats
	// Scrapes are local formatting only. Copy snapshots under the lock and never
	// wait on network I/O or a database while holding it.
	dispatch := make(map[dispatchLabel]distribution, len(d.dispatch))
	for k, v := range d.dispatch {
		dispatch[k] = v
	}
	cache := make(map[cacheLabel]uint64, len(d.cache))
	for k, v := range d.cache {
		cache[k] = v
	}
	sources := make(map[sourceLabel]distribution, len(d.sources))
	for k, v := range d.sources {
		sources[k] = v
	}
	inflight, rabbit, kafka := d.inflight, d.rabbit, d.kafka
	queues, lag, missing, partitions := d.rabbitQueues, d.kafkaLag, d.kafkaMissing, d.kafkaPartitions
	d.mu.Unlock()
	if provider != nil {
		s := provider()
		fmt.Fprintf(w, "# TYPE strata_sql_pool_connections gauge\nstrata_sql_pool_connections{state=\"open\"} %d\nstrata_sql_pool_connections{state=\"in_use\"} %d\nstrata_sql_pool_connections{state=\"idle\"} %d\n# TYPE strata_sql_pool_max_connections gauge\nstrata_sql_pool_max_connections %d\n# TYPE strata_sql_pool_wait_total counter\nstrata_sql_pool_wait_total %d\n# TYPE strata_sql_pool_wait_seconds_total counter\nstrata_sql_pool_wait_seconds_total %g\n", s.OpenConnections, s.InUse, s.Idle, s.MaxOpenConnections, s.WaitCount, s.WaitDuration.Seconds())
	}
	dispatchKeys := make([]dispatchLabel, 0, len(dispatch))
	for k := range dispatch {
		dispatchKeys = append(dispatchKeys, k)
	}
	sort.Slice(dispatchKeys, func(i, j int) bool { return fmt.Sprint(dispatchKeys[i]) < fmt.Sprint(dispatchKeys[j]) })
	if len(dispatch) > 0 {
		fmt.Fprintln(w, "# TYPE strata_dispatch_operations_total counter\n# TYPE strata_dispatch_operation_duration_seconds histogram\n# TYPE strata_dispatch_inflight gauge")
		fmt.Fprintf(w, "strata_dispatch_inflight{target=\"rabbit\"} %d\nstrata_dispatch_inflight{target=\"kafka\"} %d\n", inflight[0], inflight[1])
		for _, label := range dispatchKeys {
			value := dispatch[label]
			labels := fmt.Sprintf("target=%q,operation=%q,outcome=%q,", label.Target, label.Operation, label.Outcome)
			fmt.Fprintf(w, "strata_dispatch_operations_total{%s} %d\n", labels[:len(labels)-1], value.Count)
			histogram(w, "strata_dispatch_operation_duration_seconds", labels, value)
		}
	}
	cacheKeys := make([]cacheLabel, 0, len(cache))
	for k := range cache {
		cacheKeys = append(cacheKeys, k)
	}
	sort.Slice(cacheKeys, func(i, j int) bool { return fmt.Sprint(cacheKeys[i]) < fmt.Sprint(cacheKeys[j]) })
	if len(cache) > 0 {
		fmt.Fprintln(w, "# TYPE strata_cache_operations_total counter")
		for _, label := range cacheKeys {
			fmt.Fprintf(w, "strata_cache_operations_total{category=%q,operation=%q,outcome=%q} %d\n", label.Category, label.Operation, label.Outcome, cache[label])
		}
	}
	sourceKeys := make([]sourceLabel, 0, len(sources))
	for k := range sources {
		sourceKeys = append(sourceKeys, k)
	}
	sort.Slice(sourceKeys, func(i, j int) bool { return fmt.Sprint(sourceKeys[i]) < fmt.Sprint(sourceKeys[j]) })
	if len(sources) > 0 {
		fmt.Fprintln(w, "# TYPE strata_feed_source_duration_seconds histogram")
		for _, label := range sourceKeys {
			histogram(w, "strata_feed_source_duration_seconds", fmt.Sprintf("category=%q,outcome=%q,", label.Category, label.Outcome), sources[label])
		}
	}
	if rabbit.enabled || kafka.enabled {
		fmt.Fprintln(w, "# TYPE strata_broker_sample_ok gauge\n# TYPE strata_broker_sample_checked_seconds gauge\n# TYPE strata_broker_sample_last_success_seconds gauge\n# TYPE strata_broker_sample_errors_total counter")
	}
	for _, item := range []struct {
		name   string
		sample brokerSample
	}{{"rabbitmq", rabbit}, {"kafka", kafka}} {
		if !item.sample.enabled {
			continue
		}
		ok := 0
		if item.sample.ok {
			ok = 1
		}
		fmt.Fprintf(w, "strata_broker_sample_ok{broker=%q} %d\nstrata_broker_sample_checked_seconds{broker=%q} %d\nstrata_broker_sample_last_success_seconds{broker=%q} %d\nstrata_broker_sample_errors_total{broker=%q} %d\n", item.name, ok, item.name, item.sample.checked, item.name, item.sample.success, item.name, item.sample.errors)
	}
	// Before the first success no queue depth or lag is invented. On later errors
	// old values remain visible together with failed/stale sampling indicators.
	if rabbit.success > 0 {
		fmt.Fprintf(w, "# TYPE strata_rabbit_consumers gauge\nstrata_rabbit_consumers %d\n", queues[0].Consumers)
		fmt.Fprintln(w, "# TYPE strata_rabbit_messages gauge")
		for i, role := range []string{"work", "retry", "dead"} {
			fmt.Fprintf(w, "strata_rabbit_messages{queue_role=%q,state=\"ready\"} %d\nstrata_rabbit_messages{queue_role=%q,state=\"unacked\"} %d\n", role, queues[i].Ready, role, queues[i].Unacked)
		}
	}
	if kafka.success > 0 {
		fmt.Fprintln(w, "# TYPE strata_kafka_consumer_lag gauge\n# TYPE strata_kafka_partitions gauge\n# TYPE strata_kafka_missing_commits gauge")
		fmt.Fprintf(w, "strata_kafka_consumer_lag %d\nstrata_kafka_partitions %d\nstrata_kafka_missing_commits %d\n", lag, partitions, missing)
	}
}
