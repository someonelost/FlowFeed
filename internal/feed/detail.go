package feed

import (
	"context"

	"flowfeed/internal/domain"
)

// Detail uses the same visibility check, shared metadata and request-local
// reaction assembly as timelines. A direct link cannot resurrect cached media.
func (e *Engine) Detail(ctx context.Context, viewer, videoID int64) (domain.Card, error) {
	if videoID <= 0 || viewer < 0 {
		return domain.Card{}, domain.ErrInvalid
	}
	cards, err := e.read().assemble(ctx, viewer, []domain.Video{{ID: videoID}})
	if err != nil {
		return domain.Card{}, err
	}
	if len(cards) == 0 {
		return domain.Card{}, domain.ErrNotFound
	}
	return cards[0], nil
}
