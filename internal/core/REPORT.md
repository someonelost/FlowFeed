# Core implementation report

Scope: independently implemented only `internal/core`. No downloads, reference source reuse, commits or shared-contract edits.

## Delivered
- `Config`, `New`, and all public methods in `docs/contracts.md` with exact signatures.
- PBKDF2-HMAC-SHA256 using standard `crypto/pbkdf2`; default 600000 iterations, supported bounds 100000..2000000, 16-byte random salt, 32-byte key, constant-time comparison and bounded strict hash parsing.
- 32-byte cryptographically random session token, canonical URL-safe base64, only SHA-256 hex digest stored; configurable TTL defaults seven days. Authentication checks expiry, user existence, and strips credential fields. Logout deletes by digest. Unknown-user login performs equivalent-cost derivation; login throttling belongs to HTTP layer.
- Username/password/profile bounds, UTF-8/control-character checks, server-assigned author/timestamps/status, canonical actor-owned media paths and video/cover extension checks.
- Ownership checks for video deletion; social operations require published video. Comment ownership is checked atomically in repository because the repository read contract has no single-comment lookup.
- Public behavior intake permits impression/view/watch only, authenticated actor overrides supplied actor, idempotency ID validation, watch duration bound (5 minutes), explicit positive timestamp within one hour past / one minute future. Final review tightened the contract: zero/missing timestamps are rejected so retries retain stable identity.

## Repository argument convention
- `DeleteVideo(ctx, videoID, actorID)`
- `DeleteComment(ctx, commentID, actorID)`
- `SetReaction(ctx, kind, actorID, videoID, active)`
- `SetFollow(ctx, actorID, targetID, active)`

## Verification
Initial tests failed due to undefined service/password implementations, then passed after implementation. A strict-base64 session fixture was corrected to canonical token encoding.

- `GOPROXY=off GOTOOLCHAIN=local go test ./internal/core -count=1`: PASS.
- `GOPROXY=off GOTOOLCHAIN=local go test -cover ./internal/core`: PASS; 86.6% statement coverage.
- `GOPROXY=off GOTOOLCHAIN=local go vet ./internal/core`: PASS.
- `go test -race ./internal/core`: could not run; local toolchain reported `-race requires cgo; enable cgo by setting CGO_ENABLED=1`. No tool installation attempted.

Tests cover registration/hash salting, malformed stored parameters, credential redaction, token hashing/expiry, failed session persistence, every mutation's actor requirement, profile bounds, canonical media rejection and server ownership, unauthorized deletion, follow target checks, published-state checks, desired-state reaction handling, comments, logout digest lookup, behavior validation/timestamps and infrastructure error propagation.

## Integration requirements
HTTP must verify file existence/content before publishing, rate-limit authentication, validate cookie-origin writes and pass authenticated actor IDs. SQL mutations must repeat ownership/status checks inside transactions, enqueue domain events atomically and namespace behavior idempotency IDs by actor. Repository handles duplicate input event payload conflicts. No real MySQL/broker integration was claimed by these package tests.
