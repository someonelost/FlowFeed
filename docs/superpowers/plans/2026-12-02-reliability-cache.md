# Reliability and Cache Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** Complete approved layered caching and asynchronous reaction facts, and remove redundant hot ranking computation with recoverable Redis projections.

**Architecture:** Durable reaction intent and Outbox precede asynchronous fact materialization. Cache data classes have independent bounded TTLs. Durable heat versions make Redis projections verifiable and recoverable without an online full SQL aggregation for every refresh.

**Tech Stack:** Existing Go, MySQL, Redis, RabbitMQ and Kafka drivers only.

**Spec:** `docs/superpowers/specs/2026-12-02-reliability-cache-design.md`

## Global Constraints

- No new downloads; use existing cached dependencies and images, `GOPROXY=off`, `GOTOOLCHAIN=local`, image pull disabled.
- Independently implement business code; do not copy reference repositories.
- Preserve existing user data; migrations are additive and tests use isolated test databases/prefixes.
- Each agent owns its named files, no nested agents; main owns integration and final review. Existing explicit user request for parallel implementation overrides the skill's default serial implementation dispatch.
- Never claim 202 acceptance is fact completion, full exactly-once or production capacity.

## Task 1: Layered cache and payload reduction

Files: `internal/feed/engine.go`, new `internal/feed/policy.go`, cache policy tests, `internal/platform/config*.go`, `cmd/api/main.go`, `cmd/worker/main.go`, `.env.example`, `compose.yaml`.

Interfaces: feed.Config gains independent index head/page, card and count TTLs, plus HotResultTTL/HotSnapshotTTL. Keep CacheTTL only for compatibility if needed; production layer writes use dedicated TTL. Provide `InvalidateCounts(context.Context,int64) error` for interaction invalidation.

- [x] Write expiry/TTL bounds, jitter and payload tests. Prove author payload excludes video/count/private data and all layers expire independently.
- [x] Run new tests and record failure before implementation: `go test ./internal/feed -run 'TestCachePolicy|TestLayered|TestMetadata' -count=1`.
- [x] Implement bounded policy with 5s/30s/2m/5s defaults, 0–10% downward jitter, hot 15s/60s separate, public author-only payload/versioned keys and count-only invalidation.
- [x] Run `go test ./internal/feed ./internal/platform ./cmd/api ./cmd/worker -count=1`; report files/tests and leave owned changes reviewable in the local working tree (author identity unavailable).

## Task 2: Durable asynchronous reaction commands

Files: `internal/storage/mysql/reaction_commands.go`, `migrations/002_reaction_commands.sql`, `internal/domain/model.go`/repository contract if needed, core reaction entry, HTTP reaction handler, MySQL relation and favorites reads, `internal/feed/processor.go` reaction command case only, related tests, `web/app.js`, `cmd/smoke/main.go`, OpenAPI.

Interfaces: stable per actor/video/kind version; HTTP 202 with explicit command receipt/status; worker dispatch type `reaction.requested` calls a narrow repository command-materialization interface. Facts not updated by request, command acceptance and Outbox atomic. Idempotent same desired requests reuse identity; latest-state coalescing permits skipped obsolete transitions. Keep existing synchronous SetReaction only if needed as internal fact primitive, never HTTP path.

- [x] Write real SQL tests: accepted intent visible before worker but reactions untouched; reverse delivery/duplicates converge; deleted target rejects; no duplicate derived Outbox; command status owner isolation; request returns 202.
- [x] Run the focused test and record failure before code.
- [x] Implement command acceptance/versioned worker transaction, status and private overlays, favorites semantics. Worker emits derived effects only for materialized state transitions, with deterministic identity. Update web/smoke/OpenAPI to distinguish acceptance and completion.
- [x] Run component and real MySQL tests offline; report tests and leave owned changes reviewable in the local working tree (author identity unavailable). Do not edit hot projection/domain heat types or consumers.go.

## Task 3: Recoverable minute projection

Files: new `internal/domain/heat.go`, `migrations/003_heat_projection.sql`, `internal/storage/mysql/heat_projection.go`, behavior transaction in consumers.go, `internal/feed/projection.go`, `projection_redis.go`, `hot.go`; behavior processor section in processor.go; targeted tests.

Interfaces:

```go
type HeatUpdate struct { Version int64; Minute int64; VideoID int64; Score float64 }
type HeatSnapshot struct { Version int64; Minute int64; Buckets map[int64][]Score }
// concrete storage methods, consumed by narrow optional interfaces:
HeatVersion(context.Context) (int64, error)
HeatSnapshot(context.Context, int64) (domain.HeatSnapshot, error)
ApplyBehaviorProjection(context.Context, domain.Event) (domain.HeatUpdate, error)
```

- [x] Write tests with a versioned repo spy: healthy Redis path performs version point lookup without SQL HotScores/snapshot; missing bucket triggers rebuild; stale rebuild cannot replace newer Redis generation; duplicate/out-of-order updates cannot advance readiness incorrectly.
- [x] Run focused tests and confirm red, then implement SQL atomic version+effects and repeatable-read snapshots.
- [x] Implement stage/commit/read Lua protocol with generation TTL, empty bucket sentinels, contiguous updates and readiness validation. `Hot()` uses projected rank when version matches, otherwise a consistent snapshot fallback and rebuild.
- [x] Run real MySQL/Redis tests and existing hot pagination/degradation regressions; report counts, limitations and leave owned changes reviewable in the local working tree (author identity unavailable).

## Task 4: Integration, review and delivery

- [x] Run `go test ./... -count=1`, `go vet ./...`, `go build ./cmd/...`, `go mod verify`, `node --test web/app_test.js`, `node --check web/app.js`, Compose validation offline.
- [x] Run all four real services with Linux `go test -race -p=2 ./... -count=1 -v`; confirm new tests executed, not skipped.
- [x] Review the diff against spec, fix correctness issues and re-run covering tests. Preserve a review record with exact evidence.
- [x] Apply additive migrations to existing app DB, rebuild with existing Go/Alpine images only and run real HTTP/Rabbit/Kafka smoke. Do not reset app data/offsets.
- [x] Update README, project completion document, architecture, verification and evidence. Report completed behavior and remaining boundaries without capacity claims.

Execution note: Git commit of design/plan was attempted but rejected because this repository has no configured author identity. No identity was invented or global config changed; implementation and tests continue in the existing feature branch. Work remains reviewable in the local working tree.

Final result: all4 tasks complete and independent final integration review PASS. See docs/upgrade-final-review.md and docs/verification.md for evidence. No user data volumes removed, new downloads or remote publication.
