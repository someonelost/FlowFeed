package feed

import (
	"container/list"
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"strata/internal/domain"
)

// Cache stores shared metadata separately from viewer reactions. Implementations
// must copy byte slices, bound memory/key lifetimes and honor request cancellation.
// Aggregate receives durable SQL minute buckets and may materialize them in ZSETs.
type Cache interface {
	GetMany(context.Context, []string) (map[string][]byte, error)
	Set(context.Context, string, []byte, time.Duration) error
	Delete(context.Context, ...string) error
	ApplyHeat(context.Context, domain.Event, time.Time) error
	Aggregate(context.Context, string, map[int64][]domain.Score, time.Duration) ([]domain.Score, error)
}

type cacheWrite struct {
	key   string
	value []byte
	ttl   time.Duration
}

// Keep batch writes optional for test or custom caches.
type batchCacheWriter interface {
	setMany(context.Context, []cacheWrite) error
}

func writeCacheBatch(ctx context.Context, cache Cache, writes []cacheWrite) error {
	if batch, ok := cache.(batchCacheWriter); ok {
		return batch.setMany(ctx, writes)
	}
	return writeCacheSerial(ctx, cache, writes)
}

func writeCacheSerial(ctx context.Context, cache Cache, writes []cacheWrite) error {
	for _, w := range writes {
		if err := cache.Set(ctx, w.key, w.value, w.ttl); err != nil {
			return err
		}
	}
	return nil
}

var errCacheMiss = errors.New("cache miss")

// Each page spends a single budget on optional cache I/O. SQL, local snapshots
// and flight waiters keep their own request contexts. Only the leader runs a
// flight callback, synchronously, so the budget never needs a shared lock.
type pageRead struct {
	*Engine
	remaining time.Duration
}

func (e *Engine) read() *pageRead {
	return &pageRead{Engine: e, remaining: 250 * time.Millisecond}
}

func (r *pageRead) cacheAvailable() bool { return r.cache != nil && r.remaining > 0 }

func (r *pageRead) tryCache(ctx context.Context, op func(context.Context) error) error {
	if !r.cacheAvailable() || ctx.Err() != nil {
		return errCacheMiss
	}
	started := time.Now()
	child, cancel := context.WithTimeout(ctx, r.remaining)
	defer cancel()
	err := op(child)
	r.remaining -= time.Since(started)
	if err != nil && !errors.Is(err, errCacheMiss) {
		r.remaining = 0
	}
	return err
}

func (r *pageRead) cached(ctx context.Context, keys ...string) map[string][]byte {
	var values map[string][]byte
	err := r.tryCache(ctx, func(child context.Context) error {
		var err error
		values, err = r.cache.GetMany(child, keys)
		return err
	})
	if err != nil {
		return nil
	}
	return values
}

func (r *pageRead) store(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return r.tryCache(ctx, func(child context.Context) error {
		return r.cache.Set(child, key, value, ttl)
	})
}

type cacheEntry struct {
	position *list.Element
	value    []byte
	expires  time.Time
}
type MemoryCache struct {
	order   list.List
	mu      sync.Mutex
	entries map[string]cacheEntry
	now     func() time.Time
	max     int
	heat    map[int64]map[int64]float64
	seen    map[string]time.Time
}

// NewMemoryCache is useful for deterministic unit tests and a single-process
// development cache. Production processes should share Redis instead.
func NewMemoryCache() *MemoryCache {
	return &MemoryCache{entries: map[string]cacheEntry{}, heat: map[int64]map[int64]float64{}, seen: map[string]time.Time{}, now: time.Now, max: 4096}
}
func (m *MemoryCache) GetMany(ctx context.Context, keys []string) (map[string][]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]byte{}
	now := m.now()
	for _, key := range keys {
		if v, ok := m.entries[key]; ok {
			if now.Before(v.expires) {
				m.order.MoveToFront(v.position)
				out[key] = append([]byte(nil), v.value...)
			} else {
				m.order.Remove(v.position)
				delete(m.entries, key)
			}
		}
	}
	return out, nil
}
func (m *MemoryCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ttl <= 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	entry, exists := m.entries[key]
	if exists {
		m.order.MoveToFront(entry.position)
	} else {
		if len(m.entries) >= m.max {
			oldest := m.order.Back()
			delete(m.entries, oldest.Value.(string))
			m.order.Remove(oldest)
		}
		entry.position = m.order.PushFront(key)
	}
	entry.value, entry.expires = append([]byte(nil), value...), now.Add(ttl)
	m.entries[key] = entry
	return nil
}
func (m *MemoryCache) Delete(ctx context.Context, keys ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, key := range keys {
		if v, ok := m.entries[key]; ok {
			m.order.Remove(v.position)
		}
		delete(m.entries, key)
	}
	return nil
}
func (m *MemoryCache) ApplyHeat(ctx context.Context, e domain.Event, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	minute := e.OccurredAt / 60000
	oldest := now.UnixMilli()/60000 - 59
	for k := range m.heat {
		if k < oldest {
			delete(m.heat, k)
		}
	}
	for k, t := range m.seen {
		if !t.After(now) {
			delete(m.seen, k)
		}
	}
	if minute < oldest || minute > now.UnixMilli()/60000 || e.Data.VideoID <= 0 {
		return nil
	}
	if len(m.seen) >= 100000 {
		// Memory cache is a bounded development projection; durable SQL remains
		// authoritative if a flood exceeds this projection's safety budget.
		return nil
	}
	if _, ok := m.seen[e.ID]; ok {
		return nil
	}
	m.seen[e.ID] = now.Add(2 * time.Hour)
	if m.heat[minute] == nil {
		m.heat[minute] = map[int64]float64{}
	}
	m.heat[minute][e.Data.VideoID] += domain.HeatDelta(e)
	return nil
}
func (m *MemoryCache) Aggregate(ctx context.Context, key string, buckets map[int64][]domain.Score, ttl time.Duration) ([]domain.Score, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parts := strings.Split(key, ":")
	minute, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil || minute <= 0 {
		return nil, domain.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Match the Redis projection: callers without reconciliation data aggregate
	// the minute buckets previously populated by ApplyHeat, not an empty map.
	// A supplied bucket replaces that complete minute's projection.
	for at, rows := range buckets {
		if at < minute-59 || at > minute {
			continue
		}
		m.heat[at] = map[int64]float64{}
		for _, row := range rows {
			m.heat[at][row.VideoID] = row.Score
		}
	}
	totals := map[int64]int64{}
	for at, rows := range m.heat {
		if at < minute-59 || at > minute {
			continue
		}
		for id, score := range rows {
			totals[id] += heatUnits(score)
		}
	}
	return sortScores(totals), nil
}

type flight[T any] struct {
	done chan struct{}
	data T
	err  error
}
type flights = flightGroup[[]byte]

type flightGroup[T any] struct {
	mu      sync.Mutex
	running map[string]*flight[T]
}

func (g *flightGroup[T]) Do(ctx context.Context, key string, fn func() (T, error)) (T, error) {
	return g.do(ctx, key, fn, true)
}

func (g *flightGroup[T]) do(ctx context.Context, key string, fn func() (T, error), canRetry bool) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	g.mu.Lock()
	if g.running == nil {
		g.running = map[string]*flight[T]{}
	}
	if call, ok := g.running[key]; ok {
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-call.done:
			if canRetry && ctx.Err() == nil && (errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded)) {
				return g.do(ctx, key, fn, false)
			}
			return call.data, call.err
		}
	}
	call := &flight[T]{done: make(chan struct{})}
	g.running[key] = call
	g.mu.Unlock()
	call.data, call.err = fn()
	g.mu.Lock()
	delete(g.running, key)
	close(call.done)
	g.mu.Unlock()
	return call.data, call.err
}
