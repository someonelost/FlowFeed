package feed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"time"

	"strata/internal/domain"
	"github.com/redis/go-redis/v9"
)

const projectionLifetime = 2 * time.Hour
const emptyBucketMember = "!"

// Each staging chunk attaches expiry in the same atomic script as creation;
// disconnecting halfway through the pipeline cannot leave immortal generations.
const stageProjectionScript = `
local args={}
for i=2,#ARGV do args[#args+1]=ARGV[i] end
redis.call('ZADD',KEYS[1],unpack(args))
redis.call('PEXPIRE',KEYS[1],ARGV[1])
return 1
`

func (r *RedisCache) projectionKey() string { return r.prefix + "{hot}:projection:v2" }
func (r *RedisCache) projectionBucket(gen string, minute int64) string {
	return r.prefix + "{hot}:p:" + gen + ":m:" + strconv.FormatInt(minute, 10)
}
func projectionVersion(v int64) string { return fmt.Sprintf("%020d", v) }

var installProjectionScript = redis.NewScript(`
local old=redis.call('HGET',KEYS[1],'version')
if old and old>ARGV[1] then return 0 end
if old==ARGV[1] and tonumber(redis.call('HGET',KEYS[1],'minute') or '0')>tonumber(ARGV[3]) then return 0 end
for i=2,#KEYS do
 if redis.call('ZSCORE',KEYS[i],'!')~='0' then return -1 end
end
redis.call('HSET',KEYS[1],'version',ARGV[1],'gen',ARGV[2],'minute',ARGV[3],'dirty','0')
redis.call('PEXPIRE',KEYS[1],ARGV[4])
return 1
`)

// ReplaceProjection stages immutable generation keys, then publishes one pointer
// atomically. Newer streaming updates reject a stale snapshot at commit time.
func (r *RedisCache) ReplaceProjection(ctx context.Context, s domain.HeatSnapshot) error {
	if s.Version < 0 || s.Minute < 59 {
		return domain.ErrInvalid
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	gen := hex.EncodeToString(b[:])
	keys := []string{r.projectionKey()}
	pipe := r.client.Pipeline()
	for at := s.Minute - 59; at <= s.Minute; at++ {
		key := r.projectionBucket(gen, at)
		keys = append(keys, key)
		members := []redis.Z{{Score: 0, Member: emptyBucketMember}}
		for _, row := range s.Buckets[at] {
			if row.VideoID <= 0 || math.IsNaN(row.Score) || math.IsInf(row.Score, 0) {
				return domain.ErrInvalid
			}
			members = append(members, redis.Z{Score: float64(heatUnits(row.Score)), Member: scoreMember(row.VideoID)})
		}
		// Bound command payloads while keeping all staging keys unpublished.
		for start := 0; start < len(members); start += 500 {
			end := min(start+500, len(members))
			args := []any{projectionLifetime.Milliseconds()}
			for _, member := range members[start:end] {
				args = append(args, member.Score, member.Member)
			}
			pipe.Eval(ctx, stageProjectionScript, []string{key}, args...)
		}
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	result, err := installProjectionScript.Run(ctx, r.client, keys, projectionVersion(s.Version), gen, s.Minute, projectionLifetime.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if result < 0 {
		return errCacheMiss
	}
	return nil
}

var applyProjectionScript = redis.NewScript(`
if redis.call('HGET',KEYS[1],'gen')~=ARGV[1] then return 0 end
local version=redis.call('HGET',KEYS[1],'version')
if not version or version>=ARGV[3] then return 0 end
if version~=ARGV[2] or redis.call('HGET',KEYS[1],'dirty')~='0' then
 redis.call('HSET',KEYS[1],'dirty','1');return 0
end
local at=tonumber(ARGV[4]);local newest=tonumber(redis.call('HGET',KEYS[1],'minute'))
if at>newest then redis.call('HSET',KEYS[1],'dirty','1');return 0 end
if at>=newest-59 and at>0 then
 if redis.call('ZSCORE',KEYS[2],'!')~='0' then redis.call('HSET',KEYS[1],'dirty','1');return 0 end
 redis.call('ZADD',KEYS[2],ARGV[5],ARGV[6])
end
redis.call('HSET',KEYS[1],'version',ARGV[3])
return 1
`)

func (r *RedisCache) ApplyProjection(ctx context.Context, u domain.HeatUpdate) error {
	if u.Version == 0 {
		return nil
	}
	if u.Version < 0 || u.Minute < 0 || u.VideoID < 0 || math.IsNaN(u.Score) || math.IsInf(u.Score, 0) {
		return domain.ErrInvalid
	}
	gen, err := r.client.HGet(ctx, r.projectionKey(), "gen").Result()
	if err == redis.Nil {
		return nil
	}
	if err != nil {
		return err
	}
	return applyProjectionScript.Run(ctx, r.client, []string{r.projectionKey(), r.projectionBucket(gen, u.Minute)}, gen, projectionVersion(u.Version-1), projectionVersion(u.Version), u.Minute, heatUnits(u.Score), scoreMember(u.VideoID)).Err()
}

var readProjectionScript = redis.NewScript(`
if redis.call('HGET',KEYS[1],'gen')~=ARGV[1] or redis.call('HGET',KEYS[1],'version')~=ARGV[2] then return {'miss'} end
if ARGV[2]<ARGV[3] or redis.call('HGET',KEYS[1],'dirty')~='0' or redis.call('HGET',KEYS[1],'minute')~=ARGV[4] then return {'miss'} end
for i=3,#KEYS do if redis.call('ZSCORE',KEYS[i],'!')~='0' then return {'miss'} end end
if redis.call('EXISTS',KEYS[2])==0 then
 local args={KEYS[2],#KEYS-2}
 for i=3,#KEYS do args[#args+1]=KEYS[i] end
 redis.call('ZUNIONSTORE',unpack(args));redis.call('PEXPIRE',KEYS[2],ARGV[5])
end
local rows=redis.call('ZREVRANGE',KEYS[2],0,ARGV[6],'WITHSCORES')
local out={'ok'};for i=1,#rows do out[#out+1]=rows[i] end
return out
`)

func (r *RedisCache) ProjectedScores(ctx context.Context, version, minute int64, ttl time.Duration) ([]domain.Score, error) {
	if version < 0 || minute < 59 {
		return nil, domain.ErrInvalid
	}
	meta, err := r.client.HGetAll(ctx, r.projectionKey()).Result()
	if err != nil {
		return nil, err
	}
	gen, ver := meta["gen"], meta["version"]
	if gen == "" || ver == "" {
		return nil, errCacheMiss
	}
	if ttl <= 0 || ttl > time.Minute {
		ttl = 15 * time.Second
	}
	union := r.prefix + "{hot}:p:" + gen + ":window:" + ver + ":" + strconv.FormatInt(minute, 10)
	keys := []string{r.projectionKey(), union}
	for at := minute - 59; at <= minute; at++ {
		keys = append(keys, r.projectionBucket(gen, at))
	}
	raw, err := readProjectionScript.Run(ctx, r.client, keys, gen, ver, projectionVersion(version), minute, ttl.Milliseconds(), hotMaximum).Slice()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[0] != "ok" {
		return nil, errCacheMiss
	}
	scores := map[int64]int64{}
	for i := 1; i+1 < len(raw); i += 2 {
		member, ok := raw[i].(string)
		if !ok {
			return nil, fmt.Errorf("invalid projection member")
		}
		if member == emptyBucketMember {
			continue
		}
		scoreRaw, ok := raw[i+1].(string)
		if !ok {
			return nil, fmt.Errorf("invalid projection score")
		}
		id, err := strconv.ParseInt(member, 10, 64)
		if err != nil {
			return nil, err
		}
		score, err := strconv.ParseInt(scoreRaw, 10, 64)
		if err != nil {
			return nil, err
		}
		scores[id] = score
	}
	result := sortScores(scores)
	if len(result) > hotMaximum {
		result = result[:hotMaximum]
	}
	return result, nil
}

var _ projectionCache = (*RedisCache)(nil)
