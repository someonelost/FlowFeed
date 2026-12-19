package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"strata/internal/domain"
	"github.com/redis/go-redis/v9"
)

// RedisCache uses one hash slot for heat buckets, dedup markers and unions so
// atomic heat updates and ZUNIONSTORE also work under Redis Cluster.
type RedisCache struct {
	client *redis.Client
	prefix string
}

func NewRedisCache(client *redis.Client) *RedisCache {
	return &RedisCache{client: client, prefix: "strata:"}
}
func (r *RedisCache) GetMany(ctx context.Context, keys []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	if len(keys) == 0 {
		return out, nil
	}
	commands := make([]*redis.StringCmd, len(keys))
	pipe := r.client.Pipeline()
	// Pipelined GET supports keys across hash slots, unlike cross-slot MGET.
	for i, key := range keys {
		commands[i] = pipe.Get(ctx, r.prefix+key)
	}
	_, err := pipe.Exec(ctx)
	if err != nil && err != redis.Nil {
		return nil, err
	}
	for i, cmd := range commands {
		value, err := cmd.Bytes()
		if err == redis.Nil {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[keys[i]] = value
	}
	return out, nil
}
func (r *RedisCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	return r.client.Set(ctx, r.prefix+key, value, ttl).Err()
}
func (r *RedisCache) setMany(ctx context.Context, writes []cacheWrite) error {
	p := r.client.Pipeline()
	for _, w := range writes {
		if w.ttl > 0 {
			p.Set(ctx, r.prefix+w.key, w.value, w.ttl)
		}
	}
	_, err := p.Exec(ctx)
	return err
}
func (r *RedisCache) Delete(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	pipe := r.client.Pipeline()
	for _, key := range keys {
		pipe.Del(ctx, r.prefix+key)
	}
	_, err := pipe.Exec(ctx)
	return err
}

var heatScript = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==1 then return 0 end
redis.call('ZINCRBY',KEYS[2],ARGV[1],ARGV[2])
redis.call('PEXPIRE',KEYS[2],ARGV[3])
redis.call('SET',KEYS[1],'1','PX',ARGV[4])
redis.call('DEL',KEYS[3])
return 1
`)

func (r *RedisCache) ApplyHeat(ctx context.Context, e domain.Event, now time.Time) error {
	minute := e.OccurredAt / 60000
	current := now.UnixMilli() / 60000
	if minute < current-59 || minute > current || e.ID == "" || e.Data.VideoID <= 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(e.ID))
	dedup := r.prefix + "{hot}:seen:v2:" + hex.EncodeToString(sum[:])
	bucket := r.minuteKey(minute)
	union := r.unionKey(current)
	expiry := (minute+61)*60000 - now.UnixMilli()
	if expiry <= 0 {
		return nil
	}
	return heatScript.Run(ctx, r.client, []string{dedup, bucket, union}, heatUnits(domain.HeatDelta(e)), scoreMember(e.Data.VideoID), expiry, (2 * time.Hour).Milliseconds()).Err()
}
func (r *RedisCache) minuteKey(minute int64) string {
	return r.prefix + "{hot}:minute:v2:" + strconv.FormatInt(minute, 10)
}
func (r *RedisCache) unionKey(minute int64) string {
	return r.prefix + "{hot}:window:v2:" + strconv.FormatInt(minute, 10)
}
func scoreMember(id int64) string { return fmt.Sprintf("%020d", id) }

var unionScript = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==0 then
 local args={KEYS[1],#KEYS-1}
 for i=2,#KEYS do args[#args+1]=KEYS[i] end
 redis.call('ZUNIONSTORE',unpack(args))
 redis.call('PEXPIRE',KEYS[1],ARGV[1])
end
return redis.call('ZREVRANGE',KEYS[1],0,ARGV[2],'WITHSCORES')
`)

func (r *RedisCache) Aggregate(ctx context.Context, key string, buckets map[int64][]domain.Score, ttl time.Duration) ([]domain.Score, error) {
	parts := strings.Split(key, ":")
	minute, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil || minute <= 0 {
		return nil, domain.ErrInvalid
	}
	if ttl <= 0 || ttl > time.Minute {
		ttl = 15 * time.Second
	}
	if len(buckets) > 0 {
		// Reconciliation callers may supply complete per-minute durable buckets.
		// Publish each replacement via temporary key + RENAME to avoid partial reads.
		for at, rows := range buckets {
			if at < minute-59 || at > minute {
				continue
			}
			name := r.minuteKey(at)
			temp := name + ":seed:" + strconv.FormatInt(time.Now().UnixNano(), 10)
			pipe := r.client.TxPipeline()
			pipe.Del(ctx, temp)
			members := make([]redis.Z, 0, len(rows))
			for _, row := range rows {
				members = append(members, redis.Z{Score: float64(heatUnits(row.Score)), Member: scoreMember(row.VideoID)})
			}
			if len(members) == 0 {
				pipe.Del(ctx, name)
			} else {
				pipe.ZAdd(ctx, temp, members...)
				pipe.PExpire(ctx, temp, 2*time.Hour)
				pipe.Rename(ctx, temp, name)
			}
			if _, err := pipe.Exec(ctx); err != nil {
				return nil, err
			}
		}
		if err := r.client.Del(ctx, r.unionKey(minute)).Err(); err != nil {
			return nil, err
		}
	}
	keys := []string{r.unionKey(minute)}
	for at := minute - 59; at <= minute; at++ {
		keys = append(keys, r.minuteKey(at))
	}
	raw, err := unionScript.Run(ctx, r.client, keys, ttl.Milliseconds(), hotMaximum-1).Slice()
	if err != nil {
		return nil, err
	}
	totals := map[int64]int64{}
	for i := 0; i+1 < len(raw); i += 2 {
		member, ok := raw[i].(string)
		if !ok {
			return nil, fmt.Errorf("invalid redis score member")
		}
		scoreRaw, ok := raw[i+1].(string)
		if !ok {
			return nil, fmt.Errorf("invalid redis score value")
		}
		id, err := strconv.ParseInt(member, 10, 64)
		if err != nil {
			return nil, err
		}
		score, err := strconv.ParseInt(scoreRaw, 10, 64)
		if err != nil {
			return nil, err
		}
		totals[id] = score
	}
	return sortScores(totals), nil
}

var _ Cache = (*RedisCache)(nil)
