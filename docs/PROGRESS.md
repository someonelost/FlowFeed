# FlowFeed execution ledger — 2026-12-01

Plan: docs/superpowers/plans/2026-12-01-flowfeed.md

User authorization: immediately build accepted modular architecture; use multiple subagents in parallel. Go driver download approval requested separately; Docker/image/tool downloads are not covered by driver consent.

Decisions: empty dedicated user project directory initialized on feat/gofeed. No extra checkout needed for this new repository; agents have non-overlapping file ownership. Written spec records the already discussed architecture; user explicitly requests execution, so no repeated approval loop. Driver dependencies pinned only within user-approved modules and their required transitive dependencies. Offline commands use GOPROXY=off and GOTOOLCHAIN=local until consent.

| Producer | Consumer | Contract check |
|---|---|---|
| controller domain | core/storage/feed | read exact Go interfaces; no worker edits shared contract |
| storage Repository | core/feed/http | compile-time Store implementation assertion |
| core Service | HTTP | controller adapts HTTP to reported public methods |
| feed processors | Rabbit/Kafka runners | processors return error before message ACK/commit |
| each task | own tests | each worker reports concrete tests and results |

Driver consent: user approved four named modules and required transitive dependencies. Image consent: user approved Docker Desktop startup and MySQL/Redis/Rabbit/Kafka/Go/Alpine image families. No reference repository downloaded.

Task 1: complete — core service, validation, password/session security; auth and mutation component tests; HTTP/security independent review.
Task 2: complete — full MySQL repository, migrations and sticky routing; 9 real SQL integration tests plus unit tests on disposable test database.
Task 3: complete — cursors, index/card/count caching and coalescing, selective push/pull, fanout/backfill, Redis minute buckets and snapshot pagination; second reviewer fixed hydration/coalescing edge cases.
Task 4: complete — 4 app processes, explicit migration, HTTP/demo/media, real broker processing, loopback profiling and process metrics.
Task 5: complete — Compose built and running, full live-service tests, Linux offline race, real E2E smoke, OpenAPI/source guide/failure experiments/extension design and recorded benchmark evidence.

Review findings fixed: resource/actor order, malformed multipart acceptance, inconsistent 429, late Kafka topic empty assignment, unroutable Rabbit handling, card/count flight gaps, dead-letter replay source preservation, explicit stable behavior timestamps, browser navigation generation and dotenv-before-listener ordering. See final-fixes/final-rereview.

Security incident: dev.ps1 heuristic alert, user AV deleted file. File removal accepted and committed; no AV changes, exclusions or script reconstruction. See security-event.md. Current startup is Compose or explicit Go commands.

Final verification: all-real-infrastructure `go test ./... -count=1`, vet/build/module verify; offline Linux container race; Node navigation regression; Docker final image + real smoke all pass. Final scoped independent re-review confirmed all four findings addressed, no related blockers (docs/final-rereview.md). Final container smoke succeeded on video5, no pending outbox at final check. Keep local feat/gofeed branch: new repo has no existing base/upstream and no push/remote was requested.
