package domain

// HeatUpdate is an absolute bucket value committed with its durable version.
// Version zero denotes a duplicate/no projection change, not an empty bucket.
type HeatUpdate struct {
	Version int64
	Minute  int64
	VideoID int64
	Score   float64
}

// HeatSnapshot contains a consistent database version and all sixty minute
// buckets (including negative scores); absent minutes are explicitly empty.
type HeatSnapshot struct {
	Version int64
	Minute  int64
	Buckets map[int64][]Score
}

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
