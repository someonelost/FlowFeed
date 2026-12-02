package feed

import (
	"math"
	"time"
)

// cacheDefaults bounds direct package configuration. Environment configuration
// rejects invalid values instead, so operator mistakes are not silently hidden.
func cacheDefaults(c Config) Config {
	c.HeadIndexTTL = boundedTTL(c.HeadIndexTTL, 5*time.Second, time.Minute)
	c.PageIndexTTL = boundedTTL(c.PageIndexTTL, 30*time.Second, 10*time.Minute)
	c.CardTTL = boundedTTL(c.CardTTL, 2*time.Minute, time.Hour)
	c.CountTTL = boundedTTL(c.CountTTL, 5*time.Second, time.Minute)
	c.HotResultTTL = boundedTTL(c.HotResultTTL, 15*time.Second, time.Minute)
	c.HotSnapshotTTL = boundedTTL(c.HotSnapshotTTL, time.Minute, 5*time.Minute)
	if c.HotSnapshotTTL <= c.HotResultTTL {
		c.HotResultTTL, c.HotSnapshotTTL = 15*time.Second, time.Minute
	}
	return c
}

func boundedTTL(v, fallback, maximum time.Duration) time.Duration {
	if v < 100*time.Millisecond || v > maximum {
		return fallback
	}
	return v
}

// jitterTTL only shortens lifetime: callers can rely on the configured maximum
// staleness. Clamping also makes the deterministic test seam safe at boundaries.
func jitterTTL(base time.Duration, fraction float64) time.Duration {
	if math.IsNaN(fraction) || fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	return base - time.Duration(float64(base/10)*fraction)
}

func (e *Engine) cacheTTL(base time.Duration) time.Duration {
	if e.jitter == nil {
		return base
	}
	return jitterTTL(base, e.jitter())
}
