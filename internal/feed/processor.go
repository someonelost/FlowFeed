package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"strata/internal/domain"
)

type Processor struct {
	repo   domain.TaskStore
	engine *Engine
	cfg    Config
}

func NewProcessor(repo domain.TaskStore, engine *Engine, cfg Config) *Processor {
	return &Processor{repo, engine, defaults(cfg)}
}

func (p *Processor) Handle(ctx context.Context, event domain.Event) error {
	if event.ID == "" {
		return fmt.Errorf("%w: empty event ID", domain.ErrInvalid)
	}
	switch event.Type {
	case "reaction.requested":
		commands, ok := p.repo.(domain.ReactionCommands)
		if !ok {
			return fmt.Errorf("%w: reaction commands unavailable", domain.ErrInvalid)
		}
		return commands.ApplyReactionCommand(ctx, event)
	case "video.published":
		return p.fanout(ctx, event)
	case "video.deleted":
		if p.engine != nil {
			_ = p.engine.Invalidate(ctx, event.Data.VideoID)
		}
		return nil
	case "follow.changed":
		if err := p.backfill(ctx, event); err != nil {
			return err
		}
		return p.repo.ApplyNotification(ctx, event)
	case "reaction.changed", "comment.created", "comment.deleted":
		if err := p.repo.ApplyCounter(ctx, event); err != nil {
			return err
		}
		if p.engine != nil {
			_ = p.engine.InvalidateCounts(ctx, event.Data.VideoID)
		}
		return p.repo.ApplyNotification(ctx, event)
	default:
		return fmt.Errorf("%w: unknown task type %q", domain.ErrInvalid, event.Type)
	}
}

func (p *Processor) fanout(ctx context.Context, event domain.Event) error {
	v, err := p.repo.Video(ctx, event.Data.VideoID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if v.Status != "published" {
		return nil
	}
	if event.Data.AuthorID != v.AuthorID {
		return fmt.Errorf("%w: mismatched event author", domain.ErrInvalid)
	}
	var pullMode bool
	if routing, ok := p.repo.(interface {
		ShouldPull(context.Context, int64, int64) (bool, error)
	}); ok {
		pullMode, err = routing.ShouldPull(ctx, v.AuthorID, p.cfg.FanoutThreshold)
	} else {
		var count int64
		count, err = p.repo.FollowerCount(ctx, v.AuthorID)
		pullMode = count >= p.cfg.FanoutThreshold
		if routing, ok := p.repo.(RoutingRepository); ok && !pullMode && err == nil {
			var ids []int64
			ids, err = routing.PullAuthorIDs(ctx, []int64{v.AuthorID}, p.cfg.FanoutThreshold)
			pullMode = len(ids) > 0
		}
	}
	if err != nil {
		return err
	}
	if pullMode {
		if routing, ok := p.repo.(RoutingRepository); ok {
			if err := routing.MarkPullAuthor(ctx, v.AuthorID); err != nil {
				return err
			}
		}
		return nil
	}
	followers, err := p.repo.Followers(ctx, v.AuthorID, event.Data.AfterID, p.cfg.FanoutBatch)
	if err != nil {
		return err
	}
	if len(followers) == 0 {
		return nil
	}
	items := make([]domain.InboxItem, 0, len(followers))
	for _, id := range followers {
		if id != v.AuthorID {
			items = append(items, domain.InboxItem{UserID: id, VideoID: v.ID, AuthorID: v.AuthorID, PublishedAt: v.PublishedAt})
		}
	}
	if err = p.repo.AppendInbox(ctx, items); err != nil {
		return err
	}
	if len(followers) == p.cfg.FanoutBatch {
		last := followers[len(followers)-1]
		if last <= event.Data.AfterID {
			return fmt.Errorf("%w: fanout cursor did not advance", domain.ErrInvalid)
		}
		next := event
		next.ID = continuationID(event.ID, last)
		next.Attempts = 0
		next.Target = "rabbit"
		next.Data.AfterID = last
		if err = p.repo.Enqueue(ctx, []domain.Event{next}); err != nil {
			return err
		}
	}
	if p.engine != nil {
		_ = p.engine.Invalidate(ctx, v.ID)
	}
	return nil
}

func continuationID(root string, after int64) string {
	sum := sha256.Sum256([]byte(root + ":" + strconv.FormatInt(after, 10)))
	return "fanout:" + hex.EncodeToString(sum[:])
}

func (p *Processor) backfill(ctx context.Context, event domain.Event) error {
	if !event.Data.Active {
		return nil
	}
	actor, target := event.Data.ActorID, event.Data.TargetID
	if actor <= 0 || target <= 0 || actor == target {
		return domain.ErrInvalid
	}
	var active bool
	if relations, ok := p.repo.(interface {
		Follows(context.Context, int64, int64) (bool, error)
	}); ok {
		var err error
		active, err = relations.Follows(ctx, actor, target)
		if err != nil {
			return err
		}
	} else {
		ids, err := p.repo.FollowingIDs(ctx, actor)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if id == target {
				active = true
				break
			}
		}
	}
	if !active {
		return nil
	}
	videos, err := p.repo.ListVideos(ctx, domain.VideoQuery{AuthorID: target, Limit: p.cfg.BackfillLimit})
	if err != nil {
		return err
	}
	items := make([]domain.InboxItem, 0, len(videos))
	for _, v := range videos {
		if v.Status == "published" {
			items = append(items, domain.InboxItem{UserID: actor, VideoID: v.ID, AuthorID: target, PublishedAt: v.PublishedAt})
		}
	}
	return p.repo.AppendInbox(ctx, items)
}

type BehaviorProcessor struct {
	repo  domain.BehaviorStore
	cache Cache
	now   func() time.Time
}

func NewBehaviorProcessor(repo domain.BehaviorStore, cache Cache) *BehaviorProcessor {
	return &BehaviorProcessor{repo: repo, cache: cache, now: time.Now}
}
func (p *BehaviorProcessor) Handle(ctx context.Context, event domain.Event) error {
	if event.ID == "" || event.Type != "behavior.recorded" || event.Data.VideoID <= 0 || event.OccurredAt <= 0 {
		return fmt.Errorf("%w: malformed behavior event", domain.ErrInvalid)
	}
	switch event.Data.Kind {
	case "impression", "view", "watch", "like", "favorite", "comment":
	default:
		return fmt.Errorf("%w: unknown behavior kind", domain.ErrInvalid)
	}
	if event.Data.Delta != 1 && event.Data.Delta != -1 {
		return fmt.Errorf("%w: invalid behavior delta", domain.ErrInvalid)
	}
	if writer, ok := p.repo.(projectionWriter); ok {
		update, err := writer.ApplyBehaviorProjection(ctx, event)
		if err != nil {
			return err
		}
		if cache, ok := p.cache.(projectionCache); ok {
			child, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel()
			_ = cache.ApplyProjection(child, update)
		}
		return nil
	}
	if err := p.repo.ApplyBehavior(ctx, event); err != nil {
		return err
	}
	// Durable SQL buckets permit recovery after cache loss. Redis is a projection;
	// failure here cannot revoke a committed effect or stall Kafka indefinitely.
	if p.cache != nil {
		child, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		_ = p.cache.ApplyHeat(child, event, p.now())
	}
	return nil
}
