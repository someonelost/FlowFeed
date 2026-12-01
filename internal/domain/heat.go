package domain

// HeatDelta is shared by durable minute buckets and Redis. Weights are explicit
// product defaults, not benchmark claims. Watch time is bounded to 30 seconds.
func HeatDelta(e Event) float64 {
	d := e.Data.Delta
	switch e.Data.Kind {
	case "impression":
		return 0
	case "view":
		return float64(d)
	case "watch":
		seconds := e.Data.Duration / 1000
		if seconds < 0 {
			seconds = 0
		}
		if seconds > 30 {
			seconds = 30
		}
		return float64(seconds) / 5 * float64(d)
	case "like":
		return 3 * float64(d)
	case "favorite":
		return 4 * float64(d)
	case "comment":
		return 5 * float64(d)
	default:
		return 0
	}
}
