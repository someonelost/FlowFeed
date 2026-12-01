# Feed module report

Owned implementation: `internal/feed` only; independently authored, no reference repo copied or cloned, no dependency downloads initiated by this agent.

## Public interfaces

Exact `docs/contracts.md` engine and processor signatures implemented:
- `New(domain.Repository, Cache, Config) *Engine`
- `Discover`, `Author`, `Following`, `Favorites`, `Hot` returning `domain.Page,error`.
- `Invalidate(ctx, videoID) error`.
- `NewProcessor(repo,engine,cfg).Handle(ctx,event) error`.
- `NewBehaviorProcessor(repo,cache).Handle(ctx,event) error`.
- `NewRedisCache(*redis.Client)`, `NewMemoryCache()`.

`Cache`: `GetMany`, `Set`, `Delete`, `ApplyHeat`, `Aggregate`. Standard cache errors never revoke committed mutations. Redis configuration is parent-owned.

Optional production extension `RoutingRepository`:
```
PullAuthorIDs(context.Context, []int64, int64) ([]int64,error)
MarkPullAuthor(context.Context,int64) error
```
Storage agent has been asked to implement it in `internal/feed/ROUTING_REQUEST.md`; not yet present at report time. Without it, following read uses safe direct repair for all followed authors plus inbox. With it, only large/sticky-pull authors are directly queried, normal authors use durable inbox. Sticky promotion prevents threshold-demotion loss; no automatic demotion migration is attempted.

## Implemented behavior

- Versioned strict composite opaque cursor, JSON numeric int64 preservation, limit 1..100 (default20).
- Sort `published_at DESC,id DESC`, dedupe, bounded scanning through stale IDs.
- Discover/author index cache; card/count separate batch keys; viewer reactions fetched per viewer, never stored in shared cards.
- Current authoritative published-state batch check on every response, so deletion is not authorized by stale cache metadata.
- Follow current relationship filtering, empty-follow immediate empty result, pull/inbox merge, async historical backfill.
- Bounded fanout batch(default200), large-author threshold(default10000), deterministic continuation IDs and idempotent persistence expectations.
- Backfill(default50) rechecks current follow before populating inbox.
- Redis Lua event dedup + minute ZSET increments; 60 minute window, 2h dedup retention; padded numeric video IDs give numeric tie order.
- Redis ZUNIONSTORE materialized aggregate with 15s TTL. SQL aggregate is authoritative checkpoint; Redis aggregate is used when it matches checkpoint, recovering from cache loss/consumer projection errors. Global active result cached(default15s), immutable snapshot60s, cap1000 ranks; cursor outliving snapshot returns `domain.ErrExpired`.
- Durable behavior applied before cache heat; Redis down does not stall Kafka once SQL committed. Therefore eventual projection, no claim of global exactly-once across stores.
- In-process hotspot request coalescing for index/snapshot loads; waiters can cancel.
- Memory cache bounded4096 byte entries; heat dedup safety bound100000 entries; context honored.

## Verification executed

`GOPROXY=off GOTOOLCHAIN=local go test ./internal/feed -v`: PASS, 16 unit tests; real Redis integration explicitly SKIPPED (`FLOWFEED_TEST_REDIS` absent).

`go vet ./internal/feed`: PASS.

`go test -race ./internal/feed`: NOT EXECUTED successfully, toolchain reports `-race requires cgo; enable cgo by setting CGO_ENABLED=1`. No compiler/tool downloads attempted.

Whole repository suite built Feed successfully; unrelated then-current multipart upload test failed, sent to parent. Main integration must rerun full suite after parallel edits settle.

## Limits to state honestly

- No live Redis/MySQL/RabbitMQ/Kafka process exercised here; unit tests use deterministic in-process persistence stub and memory cache. Real Redis test is provided behind `FLOWFEED_TEST_REDIS`.
- Live author profile edits and new head index may be visible after cache TTL; deleted videos are checked authoritatively.
- Following is eventual through worker when production routing is available; UI must not promise synchronous fanout.
- Heat snapshot uses durable SQL checkpoint each refresh; does not claim Redis-only hot reads across projection outages. Benchmark before selecting checkpoint frequency.
- Hot rank intentionally limits each snapshot to top1000. Changing this cap needs memory/latency evaluation.
- Large authors are promoted permanently until an explicit migration is designed, reducing fanout but growing pull population.
- Redis hot keys use one hash slot `{hot}` for atomic scripting and unions; large-scale sharding would need partitioned aggregation design.
