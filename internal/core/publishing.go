package core

import (
	"context"

	"flowfeed/internal/domain"
)

func (s *Service) PublishVideoOnce(ctx context.Context, actor int64, v domain.Video, requestID string) (domain.Video, error) {
	if err := checkActor(actor); err != nil {
		return domain.Video{}, err
	}
	if !validBehaviorID(requestID) {
		return domain.Video{}, invalid("publish request_id")
	}
	v, err := s.publication(actor, v)
	if err != nil {
		return domain.Video{}, err
	}
	repo, ok := s.repo.(domain.PublishingRepository)
	if !ok {
		return domain.Video{}, domain.ErrInvalid
	}
	return repo.CreateVideoOnce(ctx, v, requestID)
}
