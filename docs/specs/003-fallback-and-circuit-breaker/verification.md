# 003-fallback-and-circuit-breaker verification

verified_sha: d6f185f80144f7086ffba5b5b473f2a38049105c
fix_pass_sha: 538d357c0eafc4c3ac96f9c5951e38a3116fb719
**Verdict**: FAIL
**Proofs**: `proofs.md` at d6f185f
**Verifier**: independent sub-agent (author != verifier)

## Findings

| Finding | Probe | Fix | Closed |
| --- | --- | --- | --- |
| Post-`Allow` `context.Canceled` after a prior retryable failure returns `lastErr` (`500`) instead of `context.Canceled` (`executor.go:120-129`, violates FB-05) | `p1` returned `500`, `ctx` canceled inside `breaker.Allow` for `p2`: handler returned `status=500`, `body={"error":{"message":"mock provider error (status 500)","type":"server_error","code":"provider_error"}}`, and logged `"error_code":"provider_error"` (expected `context.Canceled` / `"request_canceled"`) | In the post-`Allow` `ctx.Err()` branch, mirror the top-of-loop check: when `errors.Is(err, context.Canceled)`, return `Err: context.Canceled` instead of `lastErrOr(lastErr, err)` | 538d357 |
| Post-`Allow` `ctx.Err()` abort leaks a granted `HALF-OPEN` probe lease (`executor.go:120-129`, violates CB-04) | Real `RedisBreaker` + `miniredis` in `HALF-OPEN`: `Allow` granted `probe_token="18f040b5b29c91ecd5a43c61d6d67b48"`, `ctx` canceled before returning to executor; `exec.Execute` returned `context.Canceled` without calling `ReleaseProbe`, and a request 1s later got `Allowed:false State:half-open` (blocked until full 20s lease expiry) | If `permit.IsProbe && !permit.FailOpen` inside the post-`Allow` `ctx.Err()` branch, call `ReleaseProbe` with `outcomeContext(ctx)` before returning | 538d357 |
| `effectiveKeyTTL()` can be shorter than `ProbeLease`, expiring the Redis key mid-lease and letting all concurrent requests bypass `HALF-OPEN` (`breaker.go:57-62`, violates N4 / CB-05) | Valid env config `ATTEMPT_TIMEOUT=40s`, default `CB_COOLDOWN=30s`, default `CB_PROBE_LEASE=1m20s` loaded cleanly via `config.LoadFrom`; entering `HALF-OPEN` set `ttlAtHalfOpen=1m0s`; advancing 61s (19s before probe lease expiry) deleted `cb:p1` (`stateAfter61s=""`) and `5/5` concurrent `Allow` calls succeeded simultaneously | Include `c.ProbeLease` (e.g. `max(c.Cooldown*2, c.ProbeLease*2, minKeyTTL)`) in `effectiveKeyTTL()`, and validate explicit `KeyTTL` bounds in `Config.Validate()` | 538d357 |
| Upstream returning `context.Canceled` while HTTP `r.Context()` is active causes `200 OK` with empty body (`executor.go:163` + `handler/chat.go:82-84`, violates N5) | Real `httptest.NewServer` with provider returning `context.Canceled` while client request context stayed open: client received `status=200 content_len=0 body=""` (`Content-Length: 0`) | Only treat `context.Canceled` as client disconnect when `errors.Is(ctx.Err(), context.Canceled)`; if the upstream returned `context.Canceled` while `ctx.Err() == nil`, return an error response (non-200) instead of returning silently from `handleChatCompletions` | 538d357 |

## Notes

- `main.go:79` `WriteTimeout` sizing (`max(15s, AttemptTimeout*len(FallbackChain)+5s)`) leaves a fixed `5s` margin for per-target Redis `Allow` (`500ms`) and `outcomeTimeout` (`2s`) calls; with 3+ targets and slow Redis outcomes, worst-case execution (`37.5s` for 3 targets at `10s`) exceeds `WriteTimeout` (`35s`).
- `breaker.go:57-62` does not validate caller-supplied `KeyTTL` against `Cooldown`/`ProbeLease`, and sub-millisecond `Cooldown`/`ProbeLease` values truncate to `0` via `.Milliseconds()`.
- `config.go:270` `parseMockTargets` maps `-` to `_` in `FALLBACK_TARGET_<NAME>_*`, so distinct targets such as `mock-a` and `mock_a` share the same env override prefix (their Redis keys `cb:mock-a` and `cb:mock_a` remain distinct).
- `executor.go:154-210` skips `RecordSuccess`/`RecordFailure` when `permit.FailOpen == true`, avoiding extra latency/errors against an unreachable Redis when admission already failed open.
- `app/backend/go.mod` marks directly imported `github.com/redis/go-redis/v9` and `github.com/alicebob/miniredis/v2` as `// indirect`.
- Probes cleared: `Clock == nil` (`redis.call("TIME")`) with 20 concurrent `Allow` calls across two `RedisBreaker` instances allowed exactly `1` probe; stale `tokA` and stale `CLOSED` empty-token calls to `RecordSuccess`/`RecordFailure`/`ReleaseProbe` were ignored in `HALF-OPEN`; `REDIS_URL` errors in `config.go` and `main.go` did not leak credentials.
- Probes ran in a temporary copy outside the repo without `-race` (`gcc` is not installed on Windows `PATH`); the temp copy was deleted afterwards.
