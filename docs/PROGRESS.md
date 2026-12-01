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

Status: spec/plan written; initial implementation contracts in progress.
