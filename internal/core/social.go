package core

import (
	"context"
	"strings"

	"flowfeed/internal/domain"
)

func (s *Service) SendMessage(ctx context.Context, actor, peer int64, body, requestID string) (domain.DirectMessage, error) {
	if err := checkActor(actor); err != nil {
		return domain.DirectMessage{}, err
	}
	body = strings.TrimSpace(body)
	if actor == peer || peer <= 0 || !validText(body, 1, 2000, true) || !validBehaviorID(requestID) {
		return domain.DirectMessage{}, invalid("direct message")
	}
	repo, ok := s.repo.(domain.SocialRepository)
	if !ok {
		return domain.DirectMessage{}, domain.ErrForbidden
	}
	return repo.SendDirectMessage(ctx, actor, peer, body, requestID, s.now().UnixMilli())
}
