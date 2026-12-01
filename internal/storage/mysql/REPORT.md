# MySQL persistence implementation report

Implemented independently from the domain contract; no reference source was cloned or copied. Ownership: `internal/storage/mysql`, `migrations/001_init.sql` only. No git commit made by this worker.

## Public contract

`New(db *sql.DB) *Store` implements every `domain.Repository` method, with compile-time assertion. **DeleteVideo(ctx, videoID, actorID)** and **DeleteComment(ctx, commentID, actorID)** use resource-first ordering, matching core. `HotScores(ctx, fromMS, toMS, limit)` uses inclusive lower and exclusive upper minute bounds `[from,to)`.

`PullAuthorIDs(ctx, followedIDs, threshold)` and `MarkPullAuthor(ctx, authorID)` implement the optional Feed routing extension without expanding the shared persistence interface. Classification uses one bound SQL query. `author_delivery` persists sticky pull promotions so historical non-fanned content remains readable after follower demotion.

## Persistence guarantees

- Bound query parameters and strict `(published_at,id)` cursor; explicit empty author list returns no rows.
- Follows and reactions persist tombstones so concurrent first-state transitions lock a stable unique key. Only real transitions produce outbox effects.
- Published content status is read under a shared lock for concurrent interactions; exclusive lock reserved for soft deletion. Ownership is checked inside delete transactions.
- Video/follow/reaction/comment mutations commit business data and immutable outbox events together. Reaction/comment effects emit separate Rabbit and Kafka events.
- Outbox uses `FOR UPDATE SKIP LOCKED`, lease owner and expiry checks, retries, terminal state after 12 failures and retained error evidence. Duplicate immutable event identity is accepted; conflicting payload rejected.
- Counter, notification and behavior consumers have separate durable idempotency markers within effect transactions. Signed counters converge when inverse effects arrive before forward effects; public read representation clamps negative intermediate values.
- Kafka user event ID is namespaced by actor; identical requests succeed, conflicting payload returns `ErrConflict`. Stable client `occurred_at` is required for retries of the same ID; current core must not fill a fresh time on each retry.
- MySQL behavior records and minute heat buckets are durable; hot aggregation excludes deleted videos and orders ties by video ID.
- Feed inbox writes are idempotent, derive metadata from content, and reads filter active current follows and published state.

## Verification performed

Initial `GOPROXY=off GOTOOLCHAIN=local go test -v ./internal/storage/mysql` passed six unit tests and skipped real integration without a DSN.

SQL integration follow-up used the running MySQL 8.4 container and the **dedicated disposable `flowfeed_test` database**, with `FLOWFEED_TEST_DSN` set explicitly. `GOPROXY=off GOTOOLCHAIN=local go test -v ./internal/storage/mysql`: **all nine real integration tests and six unit tests pass**, with no skips. `go vet ./internal/storage/mysql`: passes.

Integration tests cover state transition concurrency and event cardinality; inbox follow filtering; permission checks and resource-first deletion; signed counter ordering and per-consumer deduplication; heat/view deduplication; outbox lease ownership/expiry/terminal evidence; immutable event duplicate conflict; behavior request identity; threshold/sticky pull classification; tuple pagination with equal timestamps and deleted rows; favorite/unfavorite visibility; rollback leaving no partial state or outbox effects.

Set `FLOWFEED_TEST_DSN` to an existing **disposable** MySQL 8+ database whose name contains `test`. The test suite creates schema and deletes all FlowFeed rows there, refusing other database names. `go test ./internal/storage/mysql -run Integration -v` runs actual SQL checks. No application database rows were deleted by this worker. No additional downloads, clones, or commits were made.

## Operational boundaries

- MySQL 8.0+ is required for `SKIP LOCKED`, descending indexes and CHECK support; proposed deployment is MySQL 8.4.
- Async counts can lag until consumers catch up. Durable heat aggregation repairs Redis cache loss but must be monitored for backlog.
- Historical behavior, outbox evidence, sessions and inbox rows require a documented retention/archival job for sustained production use; this implementation does not silently discard diagnostic history.
- Schema migration is plain DDL statements in `001_init.sql`; process startup migration runner is owned by controller.
