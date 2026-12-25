# Fallback Chains and Redis-Backed Circuit Breaker Specification

**Approved**: 2026-12-25 - user: "aprovado" / "sim" (R4 External behavior and R7 FB-08 confirmed)

## Problem Statement

Today `POST /v1/chat/completions` forwards every request to a single `Mock` provider with no per-attempt timeout, no fallback, and no protection against cascading upstream failures. A single provider returning `429`, `5xx`, network errors, or hanging requests causes every client request to fail or stall. This feature introduces ordered fallback chains across providers and a Redis-backed distributed circuit breaker (`CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED`) so the gateway isolates failing providers, fails fast, and succeeds through healthy fallbacks.

## Goals

- [ ] Automatically fail over across an ordered provider chain on retryable upstream failures (`429`, `5xx`, network errors, per-attempt timeouts) without ever retrying client `4xx` errors or canceled requests.
- [ ] Share circuit breaker state (`CLOSED`, `OPEN`, `HALF-OPEN`) across gateway instances via Redis using atomic transitions, including a single-probe lease in `HALF-OPEN`.
- [ ] Expose effective provider, model, and fallback count via `X-Gateway-Provider`, `X-Gateway-Model`, and `X-Gateway-Fallback-Count` headers and structured logs.
- [ ] Prove every state transition, concurrency guard, fallback rule, and fail-open behavior with automated unit and resilience tests.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Dynamic fallback routes stored in PostgreSQL | Deferred until Virtual API Keys / DB layer lands in the next Phase 1 slice. |
| Real upstream LLM HTTP adapters (OpenAI / Anthropic / Gemini) | Separate Phase 1 PR using stdlib `net/http`. |
| Streaming SSE fallback mid-stream | SSE support belongs to Phase 2. |
| Per-model circuit breaker keys (`provider:model`) | Scoped to per-provider (`cb:{provider}`) per Q2 decision; can be revisited if a model-specific failure mode needs isolation. |
| Retry with exponential backoff on the same provider | Fallback chain moves to the next target rather than sleeping/retrying the same unhealthy target. |
| OpenTelemetry metrics/traces export | Scheduled for Phase 2; structured `log/slog` logs cover Phase 1 observability. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Client `4xx` error (except `429`) triggers fallback or increments circuit breaker failure count | FB-04, CB-04 |
| N2 | `context.Canceled` (client disconnected) triggers fallback or increments circuit breaker failure count | FB-05, CB-04 |
| N3 | A provider in `OPEN` state receives upstream traffic before its cooldown expires | CB-02, CB-03 |
| N4 | Concurrent requests in `HALF-OPEN` state dispatch more than `1` probe call simultaneously | CB-05 |
| N5 | When all providers fail or are `OPEN`, the gateway returns `200` or an empty/partial body | FB-06, FB-07 |

## External behavior

| Behavior relied on | Verified by | Evidence |
| --- | --- | --- |
| Redis `EVAL` executes Lua scripts atomically (no other command or script interleaves during execution) | doc | Redis official documentation (`https://redis.io/docs/latest/develop/programmability/eval-intro/`), checked 2026-12-25: scripts execute atomically and all keys must be passed explicitly via `KEYS`. |
| Redis `TIME` inside Lua scripts (with optional test `Clock` override) | doc | Redis official documentation (`https://redis.io/docs/latest/commands/time/` and `https://redis.io/docs/latest/develop/programmability/eval-intro/`), checked 2026-12-25: scripts read server `TIME` atomically inside Redis so multi-instance clock skew cannot break cooldown or probe-lease bounds; positive `nowMs` override is used only in unit tests with an injected `Clock`. |
| Redis unavailability returns a connection/timeout error rather than silent stale state | doc | Standard `github.com/redis/go-redis/v9` client contract; verified against local Redis container and mock/closed-port tests during execution. |

## Assumptions & Open Questions

Only what no quoted reply settles: a default the code settles, one the user delegated or declined, and each question not yet asked (`n`).

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Retryable vs non-retryable upstream errors | Retryable: HTTP `429`, HTTP `5xx`, `context.DeadlineExceeded` (per-attempt timeout), and non-`*provider.Error` transport/network errors. Non-retryable: HTTP `400`–`499` except `429`, and `context.Canceled`. | Matches existing `provider.Error` design in `app/backend/internal/provider/provider.go` and domain rule "Client 4xx errors must never trigger provider fallbacks". | y - Q6 delegated |
| Redis key naming & TTL cleanup | State stored under `cb:{provider}` (hash or JSON keys declared explicitly in `KEYS`) with an inactivity TTL (`>= 2 * cooldown`, minimum `60s`) so removed providers do not leak keys indefinitely. | Prevents unbounded Redis key growth while keeping `OPEN` -> `HALF-OPEN` cooldown transitions accurate. | y - Q2 delegated |
| `HALF-OPEN` stale-probe lease expiry | Probe lease expires automatically after `max(attemptTimeout * 2, 10s)` so a crashed gateway instance never leaves a provider stuck in `HALF-OPEN` forever. | Protects availability under process crashes during the single probe request. | y - Q2 delegated |
| Response when a fallback fails with `4xx` after a retryable primary failure | Stop the chain immediately and return that `4xx` error with the effective `X-Gateway-Provider` and `X-Gateway-Fallback-Count`, without calling further targets or counting the `4xx` against the breaker. | Client `4xx` errors must never trigger further fallbacks (`N1`). | y - Q6 delegated |
| Multiple Mock providers in local dev / tests | `MockConfig` accepts an optional `Name` (default `"mock"`) and config allows declaring an ordered `FALLBACK_CHAIN` of mock targets (e.g. `mock-primary,mock-secondary`) with per-target env overrides or defaults. | Existing `provider.Mock.Name()` always returns `"mock"`; distinct names let Redis keys `cb:{provider}` and `X-Gateway-Provider` distinguish targets without needing real API keys. | y - Q1 delegated |

**Open questions:** none - all resolved or logged above.

## Answers

- Q1 (Fallback chain configuration): "vamos seguir" (confirmed recommended: static config via env/struct supporting an ordered chain including multiple named mock providers) - criteria FB-01, FB-02, FB-08
- Q2 (Circuit breaker scope & defaults): "vamos seguir" (confirmed recommended: Redis key per `provider` `cb:{provider}`, `5` consecutive failures -> `OPEN`, `30s` cooldown -> `HALF-OPEN`, `1` concurrent probe in `HALF-OPEN`, `10s` default per-attempt timeout) - criteria CB-01, CB-02, CB-03, CB-05, CB-06, CB-07, CB-08, FB-03
- Q3 (Redis unavailable behavior): "vamos seguir" (confirmed recommended: fail-open with structured error log, allowing calls to proceed) - criteria CB-09
- Q4 (Redis client library): "vamos seguir" (confirmed recommended: `github.com/redis/go-redis/v9`) - AD-001
- Q5 (Error when all providers are OPEN or fail): "vamos seguir" (confirmed recommended: `503 Service Unavailable` with `code: "all_providers_unavailable"` when all providers are skipped as `OPEN`; last upstream error when attempts were made and all failed) - criteria FB-06, FB-07
- Q6 (Must-never invariants N1–N5): "vamos seguir" (confirmed N1–N5) - criteria FB-04, FB-05, FB-06, FB-07, CB-02, CB-03, CB-04, CB-05

## User Stories

### P1: Ordered Fallback Chain ⭐ MVP

**User Story**: As an application developer calling `POST /v1/chat/completions`, I want the gateway to fail over across an ordered chain of providers on retryable errors so that transient upstream outages do not break my requests.

**Why P1**: Core resilience value of TokenGate's Phase 1 proxy.

**Acceptance Criteria**:

1. **FB-01** WHEN the primary provider returns `200` THEN the system SHALL return that response with `X-Gateway-Provider` set to the primary provider name, `X-Gateway-Model` set to the request model, and `X-Gateway-Fallback-Count: 0`.
2. **FB-02** WHEN a provider returns a retryable error (`429`, `5xx`, non-`*provider.Error` error, or per-attempt `context.DeadlineExceeded`) AND another provider follows in the chain THEN the system SHALL call the next provider in order and, on success, return `200` with `X-Gateway-Provider` set to the responding provider name, `X-Gateway-Model` set to the request model, and `X-Gateway-Fallback-Count` equal to the number of failed or skipped targets before the responding provider.
3. **FB-03** WHEN a provider attempt exceeds the configured per-attempt timeout (default `10s`) while the parent request context is still active THEN the system SHALL cancel that attempt, record a failure for that provider, and proceed to the next provider in the chain.
4. **FB-04** IF a provider returns a client `4xx` `*provider.Error` other than `429` THEN the system SHALL stop immediately without calling subsequent providers and return that exact HTTP status code, `type`, `code`, and `message`.
5. **FB-05** IF the client request context is canceled (`context.Canceled`) THEN the system SHALL stop immediately without calling subsequent providers and log the request with `error_code: "request_canceled"`.
6. **FB-06** WHEN every provider in the chain is skipped because its circuit breaker is `OPEN` (or `HALF-OPEN` with probe lease already held) THEN the system SHALL return HTTP `503` with `error.type: "server_error"` and `error.code: "all_providers_unavailable"`.
7. **FB-07** WHEN at least one provider is attempted and all remaining providers fail with retryable errors or are skipped by the circuit breaker THEN the system SHALL return the last attempted upstream error status/envelope (or `504` with `error.code: "upstream_timeout"` if the last attempt timed out, or `502` with `error.code: "upstream_error"` for a generic upstream error), never HTTP `200`.
8. **FB-08** The system SHALL reject invalid fallback/circuit-breaker configuration (empty segments, invalid characters, or duplicate names in `FALLBACK_CHAIN`; non-positive failure threshold, cooldown, or per-attempt timeout; half-open max probes not equal to `1`; or probe lease not greater than per-attempt timeout) at startup with a descriptive error.

**Independent Test**: Run `POST /v1/chat/completions` against an ordered chain of named `Mock` providers injecting `500`, `429`, latency exceeding per-attempt timeout, `400`, and canceled context; assert status codes, response bodies, and `X-Gateway-*` headers.

---

### P1: Distributed Redis-Backed Circuit Breaker ⭐ MVP

**User Story**: As a platform operator running one or more TokenGate instances, I want failing providers to trip a shared Redis-backed circuit breaker so that cascading failures are isolated and requests fail fast until the provider recovers.

**Why P1**: Required by Phase 1 roadmap and prevents latency spikes when an upstream stays degraded.

**Acceptance Criteria**:

1. **CB-01** WHILE a provider's circuit breaker is `CLOSED`, WHEN the provider accumulates `failureThreshold` (default `5`) consecutive retryable failures THEN the system SHALL atomically transition the provider's circuit breaker state in Redis to `OPEN` and record the cooldown expiry (`now + cooldown`, default `30s`).
2. **CB-02** WHILE a provider's circuit breaker is `OPEN` AND `now < openUntil` THEN the system SHALL deny execution and skip the provider without calling `ChatCompletion`.
3. **CB-03** WHILE a provider's circuit breaker is `OPEN`, WHEN `now >= openUntil` and a request checks the breaker THEN the system SHALL atomically transition the state to `HALF-OPEN`, grant the probe lease to that single request, and allow it to call `ChatCompletion`.
4. **CB-04** IF a provider returns a non-retryable client `4xx` error (except `429`) OR `context.Canceled` THEN the system SHALL NOT increment the failure counter and SHALL NOT transition the circuit breaker to `OPEN` (and if the request held a `HALF-OPEN` probe lease, SHALL release the lease back to `HALF-OPEN` without counting it as a failure).
5. **CB-05** WHILE a provider's circuit breaker is `HALF-OPEN` AND a probe lease is currently active (not yet expired) THEN the system SHALL deny all other concurrent requests for that provider so that at most `1` probe call runs upstream at a time.
6. **CB-06** WHILE a provider's circuit breaker is `HALF-OPEN`, WHEN the probe request succeeds THEN the system SHALL atomically transition the state to `CLOSED`, reset consecutive failures to `0`, and clear the probe lease.
7. **CB-07** WHILE a provider's circuit breaker is `HALF-OPEN`, WHEN the probe request fails with a retryable error or timeout THEN the system SHALL atomically transition the state back to `OPEN` and set a new cooldown expiry (`now + cooldown`).
8. **CB-08** WHILE a provider's circuit breaker is `CLOSED`, WHEN a request succeeds THEN the system SHALL reset the consecutive failure counter to `0`.
9. **CB-09** IF Redis is unreachable or returns an error during circuit breaker admission or outcome recording THEN the system SHALL fail open by allowing the upstream call to proceed and emitting a structured `error` log naming the provider and circuit breaker operation.
10. **CB-10** The system SHALL emit structured `slog` logs whenever a circuit breaker transitions state (`CLOSED` -> `OPEN`, `OPEN` -> `HALF-OPEN`, `HALF-OPEN` -> `CLOSED`, `HALF-OPEN` -> `OPEN`), including `provider`, `from_state`, and `to_state`.

**Independent Test**: Run resilience tests against a real Redis instance (or `miniredis`/test Redis server) verifying `CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED`, `HALF-OPEN` -> `OPEN` on probe failure, concurrent `HALF-OPEN` single-probe enforcement under `-race`, and fail-open behavior when Redis is unavailable.

---

### P2: Request & Chain Observability

**User Story**: As an operator debugging routing incidents, I want structured logs for each completed request to reflect the final provider, fallback count, and skipped/failed attempts so that I can diagnose degraded providers quickly.

**Why P2**: Directly supports diagnosing fallback chains without waiting for Phase 2 OpenTelemetry/worker.

**Acceptance Criteria**:

1. **OBS-01** WHEN `POST /v1/chat/completions` completes (success or failure) THEN the system SHALL set `X-Gateway-Provider` to the last attempted provider (empty when all targets were skipped as `OPEN`), `X-Gateway-Model` to the request model, and `X-Gateway-Fallback-Count` to the count of failed or skipped targets preceding the final attempt (or total skipped targets when all are `OPEN`).
2. **OBS-02** WHEN `POST /v1/chat/completions` completes THEN the structured log entry SHALL include `request_id`, `provider`, `model`, `status`, `latency_ms`, `fallback_count`, and `skipped_open_count`.

**Independent Test**: Capture `slog` JSON output during a fallback where target 1 is `OPEN`, target 2 fails with `500`, and target 3 succeeds; verify headers and structured log fields match exact counts.

---

## Sources

- `README.md` (Phase 1 Roadmap: fallback chains, Redis-backed circuit breaker, resilience tests, `X-Gateway-*` headers)
- `docs/adr/0001-go-stdlib-first.md` (stdlib-first, add Redis client only for real need)
- `app/backend/internal/provider/provider.go` (existing `Provider` interface and `Error` type preserving HTTP status codes)
- `app/backend/internal/handler/chat.go` (existing request validation, `X-Request-Id`, `X-Gateway-*` headers, structured logging)
