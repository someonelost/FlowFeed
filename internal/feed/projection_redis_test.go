package feed

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"strata/internal/domain"
	"github.com/redis/go-redis/v9"
)

func projectionRedis(t *testing.T) (context.Context, *RedisCache, int64) {
	t.Helper()
	addr := os.Getenv("STRATA_TEST_REDIS")
	if addr == "" {
		t.Skip("STRATA_TEST_REDIS not set; real projection test not executed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { client.Close() })
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	c := NewRedisCache(client)
	c.prefix = fmt.Sprintf("strata:projection:test:%d:", time.Now().UnixNano())
	t.Cleanup(func() {
		keys, _ := client.Keys(context.Background(), c.prefix+"*").Result()
		if len(keys) > 0 {
			client.Del(context.Background(), keys...)
		}
	})
	return ctx, c, time.Now().UnixMilli() / 60000
}

func TestRedisProjectionRecoversEvictionAndRejectsStaleSnapshotIntegration(t *testing.T) {
	ctx, c, minute := projectionRedis(t)
	snap := domain.HeatSnapshot{Version: 4, Minute: minute, Buckets: map[int64][]domain.Score{minute: {{VideoID: 1, Score: 8}, {VideoID: 2, Score: 3}}, minute - 1: {{VideoID: 1, Score: -3}}}}
	if err := c.ReplaceProjection(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rows, err := c.ProjectedScores(ctx, 4, minute, time.Second)
	if err != nil || len(rows) != 2 || rows[0].Score != 5 {
		t.Fatal(rows, err)
	}
	gen, err := c.client.HGet(ctx, c.projectionKey(), "gen").Result()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.client.Del(ctx, c.projectionBucket(gen, minute-20)).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ProjectedScores(ctx, 4, minute, time.Second); err == nil {
		t.Fatal("evicted empty bucket silently accepted")
	}
	if err = c.ReplaceProjection(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err = c.ApplyProjection(ctx, domain.HeatUpdate{Version: 5, Minute: minute, VideoID: 2, Score: 9}); err != nil {
		t.Fatal(err)
	}
	rows, err = c.ProjectedScores(ctx, 5, minute, time.Second)
	if err != nil || rows[0].VideoID != 2 || rows[0].Score != 9 {
		t.Fatal(rows, err)
	}
	// An in-flight older rebuild must not erase an update which has committed.
	if err = c.ReplaceProjection(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rows, err = c.ProjectedScores(ctx, 5, minute, time.Second)
	if err != nil || rows[0].Score != 9 {
		t.Fatal("stale rebuild replaced live generation", rows, err)
	}
	if _, err = c.ProjectedScores(ctx, 5, minute+1, time.Second); err == nil {
		t.Fatal("new minute accepted without complete coverage")
	}
}

func TestRedisProjectionRanksExactFifthsBeforeTopKIntegration(t *testing.T) {
	ctx, c, minute := projectionRedis(t)
	// Two split scores can displace ID 3 even with ZREVRANGE's extra row.
	buckets := map[int64][]domain.Score{
		minute:     {{VideoID: 1, Score: .2}, {VideoID: 2, Score: .2}, {VideoID: 3, Score: .6}},
		minute - 1: {{VideoID: 1, Score: .4}, {VideoID: 2, Score: .4}},
	}
	for i := range hotMaximum - 1 {
		buckets[minute] = append(buckets[minute], domain.Score{VideoID: int64(i + 5), Score: 1})
	}
	if err := c.ReplaceProjection(ctx, domain.HeatSnapshot{Version: 1, Minute: minute, Buckets: buckets}); err != nil {
		t.Fatal(err)
	}
	checkLast := func(version, wantID int64) {
		t.Helper()
		rows, err := c.ProjectedScores(ctx, version, minute, time.Second)
		if err != nil || len(rows) != hotMaximum {
			t.Fatal(len(rows), err)
		}
		if last := rows[hotMaximum-1]; last.VideoID != wantID || last.Score != .6 {
			t.Fatalf("version %d last row %+v", version, last)
		}
	}
	checkLast(1, 3)
	if err := c.ApplyProjection(ctx, domain.HeatUpdate{Version: 2, Minute: minute, VideoID: 4, Score: .6}); err != nil {
		t.Fatal(err)
	}
	checkLast(2, 4)
}

func TestRedisAggregateRanksExactFifthsIntegration(t *testing.T) {
	_, c, minute := projectionRedis(t)
	checkFractionalAggregate(t, c, minute)
}

func TestRedisProjectionGapAndAbsoluteDuplicateIntegration(t *testing.T) {
	ctx, c, minute := projectionRedis(t)
	snap := domain.HeatSnapshot{Version: 10, Minute: minute, Buckets: map[int64][]domain.Score{minute: {{VideoID: 1, Score: 1}}}}
	if err := c.ReplaceProjection(ctx, snap); err != nil {
		t.Fatal(err)
	}
	u := domain.HeatUpdate{Version: 11, Minute: minute, VideoID: 1, Score: 4}
	for i := 0; i < 2; i++ {
		if err := c.ApplyProjection(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := c.ProjectedScores(ctx, 11, minute, time.Second)
	if err != nil || len(rows) != 1 || rows[0].Score != 4 {
		t.Fatal("double application", rows, err)
	}
	// Missing version 12 must never be hidden by acknowledging version 13.
	if err = c.ApplyProjection(ctx, domain.HeatUpdate{Version: 13, Minute: minute, VideoID: 1, Score: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ProjectedScores(ctx, 11, minute, time.Second); err == nil {
		t.Fatal("version gap remained readable")
	}
	if err = c.ApplyProjection(ctx, domain.HeatUpdate{Version: 12, Minute: minute, VideoID: 1, Score: 6}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ProjectedScores(ctx, 12, minute, time.Second); err == nil {
		t.Fatal("late update cleared dirty state")
	}
	snap.Version = 13
	snap.Buckets[minute][0].Score = 7
	if err = c.ReplaceProjection(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rows, err = c.ProjectedScores(ctx, 13, minute, time.Second)
	if err != nil || rows[0].Score != 7 {
		t.Fatal(rows, err)
	}
	// A late duplicate of an older event cannot roll back an absolute score.
	if err = c.ApplyProjection(ctx, u); err != nil {
		t.Fatal(err)
	}
	rows, err = c.ProjectedScores(ctx, 13, minute, time.Second)
	if err != nil || rows[0].Score != 7 {
		t.Fatal(rows, err)
	}
}

func TestRedisProjectionStagingChunkHasAtomicExpiryIntegration(t *testing.T) {
	ctx, c, minute := projectionRedis(t)
	// Simulate a disconnected staging pipeline immediately after its first chunk.
	key := c.projectionBucket("interrupted", minute)
	if err := c.client.Eval(ctx, stageProjectionScript, []string{key}, projectionLifetime.Milliseconds(), 0, emptyBucketMember, 3, scoreMember(1)).Err(); err != nil {
		t.Fatal(err)
	}
	ttl, err := c.client.PTTL(ctx, key).Result()
	if err != nil || ttl <= 0 || ttl > projectionLifetime {
		t.Fatal("staging key has no bounded expiry", ttl, err)
	}
	if _, err = c.ProjectedScores(ctx, 0, minute, time.Second); err == nil {
		t.Fatal("unpublished staging generation became readable")
	}
}
