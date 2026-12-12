package feed

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"flowfeed/internal/domain"
	"github.com/redis/go-redis/v9"
)

func TestRedisHeatIntegration(t *testing.T) {
	address := os.Getenv("FLOWFEED_TEST_REDIS")
	if address == "" {
		t.Skip("FLOWFEED_TEST_REDIS not set; real Redis integration not executed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := redis.NewClient(&redis.Options{Addr: address})
	defer client.Close()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	c := NewRedisCache(client)
	c.prefix = fmt.Sprintf("flowfeed:test:%d:", time.Now().UnixNano())
	now := time.Now().Truncate(time.Minute)
	minute := now.UnixMilli() / 60000
	t.Cleanup(func() {
		keys, _ := client.Keys(context.Background(), c.prefix+"*").Result()
		if len(keys) > 0 {
			_ = client.Del(context.Background(), keys...).Err()
		}
	})
	event := domain.Event{ID: "same", OccurredAt: now.UnixMilli(), Data: domain.EventData{VideoID: 10, Kind: "view", Delta: 1}}
	if err := c.ApplyHeat(ctx, event, now); err != nil {
		t.Fatal(err)
	}
	if err := c.ApplyHeat(ctx, event, now); err != nil {
		t.Fatal(err)
	}
	event.ID = "tie"
	event.Data.VideoID = 2
	_ = c.ApplyHeat(ctx, event, now)
	rows, err := c.Aggregate(ctx, fmt.Sprintf("hot:window:%d", minute), nil, 15*time.Second)
	if err != nil || len(rows) != 2 || rows[0].VideoID != 10 || rows[0].Score != 1 || rows[1].VideoID != 2 {
		t.Fatalf("aggregate %+v %v", rows, err)
	}
	event.ID = "expired"
	event.OccurredAt = now.Add(-time.Hour).UnixMilli()
	_ = c.ApplyHeat(ctx, event, now)
	rows, err = c.Aggregate(ctx, fmt.Sprintf("hot:window:%d", minute), nil, 15*time.Second)
	if err != nil || rows[1].Score != 1 {
		t.Fatal(rows, err)
	}
	// An event in the oldest included minute must disappear when the window
	// crosses a minute boundary; reading a different cached window cannot retain it.
	event.ID = "boundary"
	event.Data.VideoID = 20
	event.OccurredAt = now.Add(-59 * time.Minute).UnixMilli()
	if err = c.ApplyHeat(ctx, event, now); err != nil {
		t.Fatal(err)
	}
	rows, err = c.Aggregate(ctx, fmt.Sprintf("hot:window:%d", minute), nil, 15*time.Second)
	if err != nil || len(rows) != 3 || rows[0].VideoID != 20 {
		t.Fatalf("oldest minute missing %+v %v", rows, err)
	}
	rows, err = c.Aggregate(ctx, fmt.Sprintf("hot:window:%d", minute+1), nil, 15*time.Second)
	if err != nil || len(rows) != 2 || rows[0].VideoID != 10 {
		t.Fatalf("old minute retained %+v %v", rows, err)
	}
}

func TestRedisCardBatchWritesKeepValuesAndSeparateTTLIntegration(t *testing.T) {
	address := os.Getenv("FLOWFEED_TEST_REDIS")
	if address == "" {
		t.Skip("set FLOWFEED_TEST_REDIS")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := redis.NewClient(&redis.Options{Addr: address})
	defer client.Close()
	c := NewRedisCache(client)
	c.prefix = fmt.Sprintf("flowfeed:test:%d:", time.Now().UnixNano())
	names := []string{"card:1", "count:1"}
	defer c.Delete(context.Background(), names...)
	totals := map[string]int{}
	wrapped := ObserveCache(c, func(category, op, result string, n int) {
		if op == "set" && result == "ok" {
			totals[category] += n
		}
	})
	if err := writeCacheBatch(ctx, wrapped, []cacheWrite{{names[0], []byte("author"), time.Minute}, {names[1], []byte("count"), 5 * time.Second}}); err != nil {
		t.Fatal(err)
	}
	got, err := wrapped.GetMany(ctx, names)
	if err != nil || string(got[names[0]]) != "author" || string(got[names[1]]) != "count" || totals["author"] != 1 || totals["count"] != 1 {
		t.Fatalf("values=%v metrics=%v err=%v", got, totals, err)
	}
	cardTTL := client.PTTL(ctx, c.prefix+names[0]).Val()
	countTTL := client.PTTL(ctx, c.prefix+names[1]).Val()
	if cardTTL <= 50*time.Second || countTTL <= 0 || countTTL > 5*time.Second {
		t.Fatalf("unexpected TTLs: %v and %v", cardTTL, countTTL)
	}
}
