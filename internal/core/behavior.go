package core

import (
	"context"
	"time"

	"flowfeed/internal/domain"
)

func (s *Service) RecordBehavior(ctx context.Context, actor int64, b domain.Behavior) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if !validBehaviorID(b.ID) {
		return invalid("behavior id")
	}
	if b.Kind != "impression" && b.Kind != "view" && b.Kind != "watch" {
		return invalid("behavior kind")
	}
	if b.Duration < 0 || b.Duration > (5*time.Minute).Milliseconds() || (b.Kind != "watch" && b.Duration != 0) {
		return invalid("duration_ms")
	}
	now := s.now().UTC().UnixMilli()
	// A retry must carry the original time. Filling it here would change the
	// persistence payload hash for identical requests as the server clock moves.
	if b.OccurredAt <= 0 || b.OccurredAt < now-time.Hour.Milliseconds() || b.OccurredAt > now+time.Minute.Milliseconds() {
		return invalid("behavior timestamp")
	}
	if _, err := s.publishedVideo(ctx, b.VideoID); err != nil {
		return err
	}
	b.ActorID = actor
	return s.repo.RecordBehavior(ctx, b)
}
