package feed

import (
	"context"
	"errors"
	"strings"
	"time"

	"flowfeed/internal/domain"
)

type CacheObserver func(category, operation, outcome string, count int)
type observedCache struct {
	Cache
	observe CacheObserver
}
type observedProjectionCache struct {
	*observedCache
	projection projectionCache
}

func (e *Engine) observeSource(category string, started time.Time, err error) {
	if e.cfg.OnSourceRead != nil {
		e.cfg.OnSourceRead(category, time.Since(started), err)
	}
}

// ObserveCache preserves optional projection capability instead of accidentally
// converting the production Redis cache to the SQL-only hot-ranking fallback.
func ObserveCache(base Cache, observe CacheObserver) Cache {
	if base == nil || observe == nil {
		return base
	}
	wrapped := &observedCache{Cache: base, observe: observe}
	if projection, ok := base.(projectionCache); ok {
		return &observedProjectionCache{wrapped, projection}
	}
	return wrapped
}

func observedCategory(key string) string {
	switch {
	case strings.HasPrefix(key, "index:"):
		return "index"
	case strings.HasPrefix(key, "card:"):
		return "author"
	case strings.HasPrefix(key, "count:"):
		return "count"
	case strings.HasPrefix(key, "hot:active:"):
		return "hot_active"
	case strings.HasPrefix(key, "hot:snapshot:"):
		return "hot_snapshot"
	case strings.HasPrefix(key, "recommend:snapshot:"):
		return "recommendation"
	default:
		return "other"
	}
}

func (c *observedCache) GetMany(ctx context.Context, keys []string) (map[string][]byte, error) {
	values, err := c.Cache.GetMany(ctx, keys)
	totals := map[[2]string]int{}
	for _, key := range keys {
		outcome := "miss"
		if err != nil {
			outcome = "error"
		} else if _, ok := values[key]; ok {
			outcome = "hit"
		}
		totals[[2]string{observedCategory(key), outcome}]++
	}
	for label, count := range totals {
		c.observe(label[0], "get", label[1], count)
	}
	return values, err
}
func (c *observedCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	err := c.Cache.Set(ctx, key, value, ttl)
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	c.observe(observedCategory(key), "set", outcome, 1)
	return err
}
func (c *observedCache) setMany(ctx context.Context, writes []cacheWrite) error {
	if _, ok := c.Cache.(batchCacheWriter); !ok {
		var first error
		for _, w := range writes {
			if err := c.Set(ctx, w.key, w.value, w.ttl); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
	err := writeCacheBatch(ctx, c.Cache, writes)
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	totals := map[string]int{}
	for _, w := range writes {
		totals[observedCategory(w.key)]++
	}
	for category, count := range totals {
		c.observe(category, "set", outcome, count)
	}
	return err
}
func (c *observedCache) Delete(ctx context.Context, keys ...string) error {
	err := c.Cache.Delete(ctx, keys...)
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	for _, key := range keys {
		c.observe(observedCategory(key), "delete", outcome, 1)
	}
	return err
}
func (c *observedProjectionCache) ProjectedScores(ctx context.Context, version, minute int64, ttl time.Duration) ([]domain.Score, error) {
	scores, err := c.projection.ProjectedScores(ctx, version, minute, ttl)
	outcome := "ok"
	if errors.Is(err, errCacheMiss) {
		outcome = "miss"
	} else if err != nil {
		outcome = "error"
	}
	c.observe("projection", "projection", outcome, 1)
	return scores, err
}
func (c *observedProjectionCache) ReplaceProjection(ctx context.Context, snapshot domain.HeatSnapshot) error {
	err := c.projection.ReplaceProjection(ctx, snapshot)
	c.recordProjection(err)
	return err
}
func (c *observedProjectionCache) ApplyProjection(ctx context.Context, update domain.HeatUpdate) error {
	err := c.projection.ApplyProjection(ctx, update)
	c.recordProjection(err)
	return err
}
func (c *observedProjectionCache) recordProjection(err error) {
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	c.observe("projection", "projection", outcome, 1)
}
