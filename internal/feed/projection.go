package feed

import (
	"context"
	"flowfeed/internal/domain"
	"time"
)

type projectionRepository interface {
	HeatVersion(context.Context) (int64, error)
	HeatSnapshot(context.Context, int64) (domain.HeatSnapshot, error)
}
type projectionWriter interface {
	ApplyBehaviorProjection(context.Context, domain.Event) (domain.HeatUpdate, error)
}
type projectionCache interface {
	ProjectedScores(context.Context, int64, int64, time.Duration) ([]domain.Score, error)
	ReplaceProjection(context.Context, domain.HeatSnapshot) error
	ApplyProjection(context.Context, domain.HeatUpdate) error
}

func (e *Engine) hotScores(ctx context.Context, minute int64) ([]domain.Score, error) {
	if repo, ok := e.repo.(projectionRepository); ok {
		version, err := repo.HeatVersion(ctx)
		if err != nil {
			return nil, err
		}
		cache, canProject := e.cache.(projectionCache)
		if canProject {
			if scores, err := cache.ProjectedScores(ctx, version, minute, e.cfg.HotResultTTL); err == nil {
				return scores, nil
			}
		}
		started := time.Now()
		snap, err := repo.HeatSnapshot(ctx, minute)
		e.observeSource("hot_rebuild", started, err)
		if err != nil {
			return nil, err
		}
		if canProject {
			_ = cache.ReplaceProjection(ctx, snap)
		}
		totals := map[int64]float64{}
		for at, rows := range snap.Buckets {
			if at < minute-59 || at > minute {
				continue
			}
			for _, row := range rows {
				totals[row.VideoID] += row.Score
			}
		}
		scores := sortScores(totals)
		if len(scores) > hotMaximum {
			scores = scores[:hotMaximum]
		}
		return scores, nil
	}
	// Lightweight test/custom repositories can retain the durable SQL baseline.
	// Production MySQL supplies the versioned snapshot contract above.
	return e.repo.HotScores(ctx, (minute-59)*60000, (minute+1)*60000, hotMaximum)
}
