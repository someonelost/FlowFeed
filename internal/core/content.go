package core

import (
	"context"
	"strings"

	"flowfeed/internal/domain"
)

func (s *Service) PublishVideo(ctx context.Context, actor int64, v domain.Video) (domain.Video, error) {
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
	return s.repo.CreateVideo(ctx, v)
}

func (s *Service) DeleteVideo(ctx context.Context, actor, videoID int64) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if videoID <= 0 {
		return invalid("video_id")
	}
	v, err := s.repo.Video(ctx, videoID)
	if err != nil {
		return err
	}
	if v.AuthorID != actor {
		return domain.ErrForbidden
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

func (s *Service) CreateComment(ctx context.Context, actor, videoID int64, body string) (domain.Comment, error) {
	if err := checkActor(actor); err != nil {
		return domain.Comment{}, err
	}
	body = strings.TrimSpace(body)
	if !validText(body, 1, 1000, true) {
		return domain.Comment{}, invalid("comment body")
	}
	if _, err := s.publishedVideo(ctx, videoID); err != nil {
		return domain.Comment{}, err
	}
	return s.repo.CreateComment(ctx, domain.Comment{
		VideoID: videoID, AuthorID: actor, Body: body, CreatedAt: s.now().UTC().UnixMilli(),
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
