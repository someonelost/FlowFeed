# HTTP integration and security review

Scope: `internal/httpapi`, `internal/media`, browser client, core-to-repository integration. Reviewer authored only `internal/httpapi/server_test.go` and this report. No production files changed; no downloads, external services, reference repository reads, or git commits.

## Tests added

Uses the real `core.Service`, actual HTTP middleware/router and Feed cache object with an explicitly scoped fake persistence implementation. Embedding the rest of `domain.Repository` makes unexpected persistence calls panic rather than silently succeeding. These are HTTP/component tests, not real MySQL/broker integration.

- Anonymous access denied for fourteen protected endpoints.
- Authenticated cookie writes require matching Origin; absent/cross-site Origin and cross-site Fetch Metadata are denied without persistence changes.
- Authenticated Bearer clients can write without Origin; supplied cross-site Origin remains forbidden.
- `/me` does not serialize password fields; API no-store, nosniff, frame denial, CSP and request IDs are present.
- Unknown JSON fields, trailing JSON/garbage, overlong request body, invalid profile fields and non-JSON content type are rejected before writes.
- Cross-owner video deletion is forbidden; video/comment deletion passes resource ID and authenticated actor in repository contract order.
- Explicit boolean state is required; null/missing active, invalid IDs/cursors/limits/notification inputs fail.
- Actual register/login/me/logout flow validates password hashing and session storage; cookie has HttpOnly/SameSite/Secure and logout revokes session.
- Liveness remains available while database readiness returns 503; login burst limiting works and must retain the standard error envelope.
- Malformed multipart after one complete file must not be accepted as a successful upload.

## Verification and findings

Initial run was blocked by the pending migrations Go embed package. Once available, `GOPROXY=off GOTOOLCHAIN=local go test ./internal/httpapi -count=1` compiled. All ordinary auth, CSRF, ownership, validation and login flow cases passed. The multipart regression failed: HTTP 201 returned instead of 400. An additional strict error-envelope assertion was added after confirming rate limiting.

### Important: malformed multipart accepted

`upload` treats every `MultipartReader.NextPart` error like a clean EOF. A request can include a valid first video and then malformed MIME headers; the first video is saved successfully, the parser fails on the next part, and the handler returns 201. The regression test `TestMultipartUploadRequiresCompleteBody` reproduces this. Only `io.EOF` should end a successful parse; all other parser errors must return an invalid-input response. Iterate to EOF with an explicit part-count limit so a fourth part cannot be ignored. Consider cleanup of prior saved assets when a later part fails.

### Important: resource/actor argument-order mismatch at persistence boundary

At review time, `core` called repository delete methods as `(resourceID, actorID)`, matching `docs/contracts.md` repository conventions and the new HTTP tests. MySQL declared its implementations `(actorID, resourceID)`, so both implementations compiled despite the semantic mismatch. Parent and MySQL worker were notified to standardize ordering and update real SQL tests/report. HTTP-to-core argument order was already correct.

### Minor: inconsistent rate-limit error envelope

Register, login and behavior handlers initially returned `{"error":"rate limited"}` for 429, while the shared contract requires `{"error":{"code":"rate_limited","message":"..."}}`. Middleware write limiting used the expected envelope. The login burst regression now asserts the common shape.

### Operational boundaries

- JSON content-type uses a prefix check and therefore also accepts strings such as `application/jsonp`. Prefer `mime.ParseMediaType` and exact media-type matching when tightening input validation.
- Cookie Origin matching compares the connection TLS state and Host. A later TLS-terminating reverse proxy must define a trusted external-origin configuration; never trust arbitrary client X-Forwarded headers.
- Local media URLs are publicly served independently of content publication status, including an uploaded asset before publication and after video soft deletion. Feed reads can still filter deleted content, but moderation/private-content requirements in A will need a media access/lifecycle policy and caching rules.
- Browser values are inserted using `textContent`; no user-content `innerHTML` sink was found in the inspected client. CSP uses same-origin scripts, and auth cookies are HttpOnly. This is a source review, not browser execution evidence.
