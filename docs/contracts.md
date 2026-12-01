# Shared execution contract

Read internal/domain/*.go first. Do not edit these shared files without asking controller. Module import prefix: flowfeed. Unix timestamps are milliseconds. Numeric IDs are MySQL auto increment (zero on create, set in returned model). PublishedAt is server generated. All repository methods receive context.

## Events
- Event.Target = "rabbit" for tasks and "kafka" for behavior.
- Rabbit types: video.published, video.deleted, follow.changed, reaction.changed, comment.created, comment.deleted.
- Data.VideoID/AuthorID identify video and owner. ActorID is authenticated actor. Follow TargetID is followed author. Kind is "like" or "favorite" for reactions. Delta is +1/-1 for state transitions. Active is final state. PublishedAt is video's original sort timestamp. AfterID is fanout follower pagination continuation.
- Publishing video, follow state transitions, reaction state transitions, comment create/delete enqueue events in their SQL transaction. Repeated desired-state writes return changed=false and enqueue nothing. Deleted video/comment ownership must be checked in the transaction.
- Kafka event Type="behavior.recorded", Data.Kind="impression"/"view"/"watch" or server-generated "like"/"favorite"/"comment"; Data.Delta is signed occurrence delta, Data.Duration is watch ms. All event IDs globally unique. User behavior external ID is namespaced by actor before outbox insert, with identical retries accepted but conflicting payload rejected.
- A repository mutation emits one rabbit event and, for reaction/comment state changes, a second kafka behavior event. IDs differ; event body actor/video/time preserved.
- Heat weights use domain.HeatDelta(event). Redis and SQL MUST share this calculation.
- ApplyCounter, ApplyNotification, ApplyBehavior each use a distinct inbox consumer key + event ID in a transaction. Failed processing rolls back both marker and effects. Counters add signed deltas without clamping on write; display can clamp at zero so out-of-order inverse transitions converge correctly.
- ClaimOutbox(ctx,owner,limit,leaseUntilMS) leases due undelivered rows. ACK/fail can only update a row with matching owner and an unexpired lease. FailOutbox receives next retry timestamp; after 12 failed attempts mark terminal and retain diagnostics. Reclaim expired leases. Do not delete evidence.

## Feed / API contract
- Feed New(repo domain.Repository, cache Cache, cfg Config) *Engine. Public methods Discover(ctx,viewer,cursor,limit), Author(ctx,viewer,author,cursor,limit), Following(ctx,viewer,cursor,limit), Favorites(ctx,viewer,cursor,limit), Hot(ctx,viewer,cursor,limit), each returns (domain.Page,error). Invalidate(ctx,videoID) error.
- Config includes FanoutThreshold int64, FanoutBatch int, BackfillLimit int, CacheTTL time.Duration, Now func()time.Time. Defaults must be documented.
- Processor NewProcessor(repo,engine,cfg), Handle(ctx,event) error. Behavior NewBehaviorProcessor(repo,cache), Handle(ctx,event) error. Error means do not ACK/commit; deleted content events must not retry indefinitely.
- Feed Cache interface is owned by feed agent. Include NewRedisCache(*redis.Client), plus a memory cache constructor for unit tests. MySQL fallback must remain correct if Redis down; cache errors are not business errors.
- A following list MUST NOT include own posts unless explicitly followed (self-follow forbidden). Filter current followed authors when assembling inbox cards; soft-deleted content must never appear from stale card cache. Empty following returns [] without querying global content.
- Card assembly batches Videos, Users, Counts and Reactions. Index/card/count keys are separate. Never cache viewer-specific reaction in shared cards.
- Hot pagination caches one score snapshot and walks that snapshot with a versioned opaque cursor. Snapshot expiry returns domain.ErrExpired. Skip deleted/unpublished entries while advancing snapshot position, preserving no duplicates.
- Auth header: Authorization: Bearer <token> or flowfeed_session cookie. HTTP route prefix /api/v1. JSON errors {"error":{"code":"...","message":"..."}}. Success raw model/page JSON. HTTP assembly owned by controller.

## Core public contract
New(repo domain.Repository, cfg Config) *Service. Config: SessionTTL time.Duration; PasswordIterations int; Now func()time.Time.
Register(ctx, username,password,displayName string) (domain.User,error)
Login(ctx,username,password string) (string,domain.User,error)
Authenticate(ctx,token string) (domain.User,error)
Logout(ctx,token string) error
UpdateProfile(ctx,actor int64,displayName,bio string) (domain.User,error)
PublishVideo(ctx,actor int64,v domain.Video) (domain.Video,error)
DeleteVideo(ctx,actor,videoID int64) error
Follow(ctx,actor,target int64,active bool) (bool,error)
React(ctx,actor,videoID int64,kind string,active bool) (bool,error)
CreateComment(ctx,actor,videoID int64,body string) (domain.Comment,error)
DeleteComment(ctx,actor,commentID int64) error
RecordBehavior(ctx,actor int64,b domain.Behavior) error
Ownership/security is checked by service and inside SQL write transaction. Password PBKDF2-HMAC-SHA256 via standard crypto/pbkdf2; 600000 iterations default, 16+ random salt, constant-time compare, bounded stored parameters. Session token 32 cryptographic random bytes, only SHA256 hex hash in DB; 7-day configurable TTL. Username ASCII [a-z0-9_]{3,32}; password length 10..128 bytes; display name <=64 runes; bio <=500; title 1..120; description <=2000; comment 1..1000 runes. User role defaults user. Only published local-media paths belonging to actor accepted; API validates filesystem ownership before service call. Service still validates canonical /media/<actor>/ prefix without traversal.

## Parallel safety
core owns internal/core. storage owns internal/storage/mysql and migrations. feed owns internal/feed. Controller owns all other paths. Do not commit while other workers write; controller integrates commits. Do not modify go.mod/go.sum. Dependencies approved: mysql v1, go-redis/v9, amqp091-go v1, kafka-go v0.4 and required transitive deps only. No other downloads, image pulls, package installs, reference clones or subagents. Test with GOPROXY=off GOTOOLCHAIN=local; ask controller if dependency absent. Build tags may guard service-dependent integration tests, but production behavior must be real (no stub success responses).
