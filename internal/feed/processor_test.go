package feed

import (
	"context"
	"errors"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

func TestFanoutBatchesWithDeterministicContinuation(t *testing.T) {
	v := video(10, 2, 100)
	r := &testRepo{videos: map[int64]domain.Video{10: v}, followers: []int64{3, 4, 5}, followerCount: 3}
	e := New(r, nil, Config{FanoutBatch: 2})
	p := NewProcessor(r, e, Config{FanoutBatch: 2})
	event := domain.Event{ID: "published", Type: "video.published", OccurredAt: 100, Data: domain.EventData{VideoID: 10, AuthorID: 2, PublishedAt: 100}}
	if err := p.Handle(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if len(r.inboxWrites) != 2 || len(r.enqueued) != 1 || r.enqueued[0].Data.AfterID != 4 {
		t.Fatalf("batch %+v continuation %+v", r.inboxWrites, r.enqueued)
	}
	id := r.enqueued[0].ID
	_ = p.Handle(context.Background(), event)
	if r.enqueued[1].ID != id {
		t.Fatal("continuation ID not stable")
	}
}
func TestLargeAuthorSkipsFanoutAndDeletedVideoIsTerminal(t *testing.T) {
	v := video(10, 2, 100)
	r := &testRepo{videos: map[int64]domain.Video{10: v}, followerCount: 100}
	p := NewProcessor(r, engineFor(r), Config{FanoutThreshold: 10})
	event := domain.Event{ID: "a", Type: "video.published", Data: domain.EventData{VideoID: 10, AuthorID: 2}}
	if err := p.Handle(context.Background(), event); err != nil || len(r.inboxWrites) != 0 {
		t.Fatalf("large author fanout: %v", err)
	}
	delete(r.videos, 10)
	if err := p.Handle(context.Background(), event); err != nil {
		t.Fatalf("deleted content retried: %v", err)
	}
}
func TestBackfillUsesCurrentRelationshipAndClampsHistory(t *testing.T) {
	rows := []domain.Video{video(4, 2, 200), video(3, 2, 100), video(2, 2, 50)}
	r := &testRepo{following: []int64{2}, listed: rows}
	p := NewProcessor(r, engineFor(r), Config{BackfillLimit: 2})
	e := domain.Event{ID: "follow", Type: "follow.changed", Data: domain.EventData{ActorID: 1, TargetID: 2, Active: true}}
	if err := p.Handle(context.Background(), e); err != nil || len(r.inboxWrites) != 2 {
		t.Fatal(r.inboxWrites, err)
	}
	r.inboxWrites = nil
	r.following = nil
	if err := p.Handle(context.Background(), e); err != nil || len(r.inboxWrites) != 0 {
		t.Fatal("stale follow populated inbox", err)
	}
}

type brokenCache struct{ Cache }

func (brokenCache) ApplyHeat(context.Context, domain.Event, time.Time) error {
	return errors.New("redis unavailable")
}
func TestBehaviorPersistsBeforeCacheAndRedisFailureDoesNotBlock(t *testing.T) {
	r := &testRepo{}
	p := NewBehaviorProcessor(r, brokenCache{})
	e := domain.Event{ID: "v", Type: "behavior.recorded", OccurredAt: time.Now().UnixMilli(), Data: domain.EventData{VideoID: 1, ActorID: 2, Kind: "view", Delta: 1}}
	if err := p.Handle(context.Background(), e); err != nil || len(r.applied) != 1 {
		t.Fatalf("durable fallback: %v %+v", err, r.applied)
	}
}
