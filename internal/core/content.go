package core

import (
	"context"
	"strings"

	"strata/internal/domain"
)

func (s *Service) PublishVideo(ctx context.Context, actor int64, v domain.Video) (domain.Video, error) {
	v, err := s.publication(actor, v)
	if err != nil {
		return domain.Video{}, err
	}
	return s.repo.CreateVideo(ctx, v)
}

func (s *Service) publication(actor int64, v domain.Video) (domain.Video, error) {
	if err := checkActor(actor); err != nil {
		return domain.Video{}, err
	}
	v.Title, v.Description = strings.TrimSpace(v.Title), strings.TrimSpace(v.Description)
	if !validText(v.Title, 1, 120, false) || !validText(v.Description, 0, 2000, true) {
		return domain.Video{}, invalid("video title or description")
	}
	if !validMediaPath(actor, v.MediaPath, false) || (v.CoverPath != "" && !validMediaPath(actor, v.CoverPath, true)) {
		return domain.Video{}, invalid("media path")
	}
	v.ID, v.AuthorID, v.Status = 0, actor, "published"
	v.CreatedAt = s.now().UTC().UnixMilli()
	v.PublishedAt = v.CreatedAt
	return v, nil
}

func (s *Service) DeleteVideo(ctx context.Context, actor, videoID int64) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if videoID <= 0 {
		return invalid("video_id")
	}
	return s.repo.DeleteVideo(ctx, videoID, actor)
}

func (s *Service) Follow(ctx context.Context, actor, target int64, active bool) (bool, error) {
	if err := checkActor(actor); err != nil {
		return false, err
	}
	if target <= 0 || actor == target {
		return false, invalid("follow target")
	}
	if _, err := s.repo.User(ctx, target); err != nil {
		return false, err
	}
	return s.repo.SetFollow(ctx, actor, target, active)
}

// React preserves the original synchronous baseline for internal comparison
// tests. HTTP handlers must use SubmitReaction and its durable 202 receipt.
func (s *Service) React(ctx context.Context, actor, videoID int64, kind string, active bool) (bool, error) {
	if err := checkActor(actor); err != nil {
		return false, err
	}
	if kind != "like" && kind != "favorite" {
		return false, invalid("reaction kind")
	}
	if _, err := s.publishedVideo(ctx, videoID); err != nil {
		return false, err
	}
	return s.repo.SetReaction(ctx, kind, actor, videoID, active)
}

// SubmitReaction accepts a durable command. The worker owns fact materialization.
func (s *Service) SubmitReaction(ctx context.Context, actor, videoID int64, kind string, active bool, requestID string) (domain.ReactionCommand, error) {
	if err := checkActor(actor); err != nil {
		return domain.ReactionCommand{}, err
	}
	if videoID <= 0 || (kind != "like" && kind != "favorite") || !validBehaviorID(requestID) {
		return domain.ReactionCommand{}, invalid("reaction command")
	}
	commands, ok := s.repo.(domain.ReactionCommands)
	if !ok {
		return domain.ReactionCommand{}, domain.ErrInvalid
	}
	return commands.AcceptReaction(ctx, kind, actor, videoID, active, requestID)
}

func (s *Service) ReactionCommand(ctx context.Context, actor int64, id string) (domain.ReactionCommand, error) {
	if err := checkActor(actor); err != nil {
		return domain.ReactionCommand{}, err
	}
	commands, ok := s.repo.(domain.ReactionCommands)
	if !ok {
		return domain.ReactionCommand{}, domain.ErrInvalid
	}
	return commands.ReactionCommand(ctx, actor, id)
}

func (s *Service) CreateComment(ctx context.Context, actor, videoID int64, body, requestID string) (domain.Comment, error) {
	if err := checkActor(actor); err != nil {
		return domain.Comment{}, err
	}
	body = strings.TrimSpace(body)
	if !validText(body, 1, 1000, true) {
		return domain.Comment{}, invalid("comment body")
	}
	if requestID != "" && !validBehaviorID(requestID) {
		return domain.Comment{}, invalid("request_id")
	}
	if _, err := s.publishedVideo(ctx, videoID); err != nil {
		return domain.Comment{}, err
	}
	return s.repo.CreateComment(ctx, domain.Comment{
		VideoID: videoID, AuthorID: actor, Body: body, CreatedAt: s.now().UTC().UnixMilli(), RequestID: requestID,
	})
}

// The repository locks the comment row and verifies ownership atomically; the
// shared read contract deliberately does not expose a deleted comment lookup.
func (s *Service) DeleteComment(ctx context.Context, actor, commentID int64) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if commentID <= 0 {
		return invalid("comment_id")
	}
	return s.repo.DeleteComment(ctx, commentID, actor)
}

// ListComments only fetches public authors for visible rows, excluding the lookahead.
func (s *Service) ListComments(ctx context.Context, videoID int64, cursor domain.Cursor, limit int) ([]domain.Comment, map[int64]domain.User, bool, error) {
	if videoID <= 0 || limit < 1 || limit > 50 {
		return nil, nil, false, domain.ErrInvalid
	}
	rows, err := s.repo.Comments(ctx, videoID, cursor, limit+1)
	if err != nil {
		return nil, nil, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	authors := make(map[int64]domain.User)
	if len(rows) == 0 {
		return []domain.Comment{}, authors, false, nil
	}
	ids := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if !seen[row.AuthorID] {
			seen[row.AuthorID] = true
			ids = append(ids, row.AuthorID)
		}
	}
	users, err := s.repo.Users(ctx, ids)
	if err != nil {
		return nil, nil, false, err
	}
	for _, id := range ids {
		if u, ok := users[id]; ok {
			authors[id] = publicUser(u)
		}
	}
	return rows, authors, more, nil
}
