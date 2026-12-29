# Admin Observability & Sandbox API Specification

**Status:** Implemented

## Problem Statement

Phase 2 completed TokenGate's core governance, resilience, and asynchronous telemetry pipeline (`telemetry_events`, `api_keys`, `budget_usage`, and Redis-backed circuit breakers), but operators and the upcoming Phase 3 Next.js dashboard + interactive public Sandbox have no HTTP API to:

1. Query aggregated gateway observability metrics (request volume, error/fallback rates, P50/P95 latency, USD spend vs. monthly key budgets, provider/model/status breakdowns, and chart timeseries) from PostgreSQL.
2. Search and paginate privacy-safe request telemetry logs across operational filters without ever exposing raw prompts, completions, API keys, or raw PII.
3. Inspect configured fallback routes and live Redis circuit breaker states (`closed`, `open`, `half-open`) per provider without leaking provider API keys.
4. Exercise fault injection (latency, `429`, `500`), fallback + circuit breaker transitions, PII guardrails (`off`, `block`, `redact`), and SSE streaming through a public, rate-limited, strictly Mock-Provider-only Sandbox endpoint.
5. Call the gateway from a separate browser frontend origin using configurable CORS rules.

## Goals

- Expose three `ADMIN_API_KEY`-protected observability endpoints: `GET /admin/metrics/overview`, `GET /admin/logs`, and `GET /admin/routes`.
- Expose a toggleable, rate-limited, strictly Mock-Provider-only public endpoint `POST /sandbox/chat/completions` supporting non-streaming and SSE streaming with fault injection, isolated circuit breaker + fallback demonstration, and real PII guardrail modes.
- Add configurable CORS middleware (`CORS_ALLOWED_ORIGINS`) with a safe default (disabled when unset) and explicit `X-Gateway-*` / `X-RateLimit-*` exposed headers.
- Preserve 100% compatibility with all existing gateway endpoints, privacy invariants, and Go stdlib-first architecture (`docs/adr/0001-go-stdlib-first.md`).

## Out of Scope

| Feature | Reason |
| --- | --- |
| Next.js frontend UI (`app/frontend/`) | Covered by upcoming Phase 3 specs (Specs 014–015) that will consume these APIs. |
| Mutating routes or circuit breaker config at runtime via HTTP | Spec 013 provides read-only route and breaker inspection (`GET /admin/routes`); dynamic route CRUD is deferred. |
| Allowing Sandbox requests to invoke real paid LLM providers | Non-negotiable cost and security isolation boundary; Sandbox is strictly Mock-Provider-only. |
| End-user OAuth / RBAC login for the admin API | Admin routes continue using constant-time `Authorization: Bearer <ADMIN_API_KEY>` authentication. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Expose raw prompts, completions, plaintext virtual API keys, provider API keys, or raw PII values in `/admin/metrics/overview`, `/admin/logs`, `/admin/routes`, or `/sandbox/chat/completions` responses or logs | OBS-02, OBS-03, SBX-03 |
| N2 | Allow `POST /sandbox/chat/completions` to call any real external/paid provider adapter, touch production virtual key budgets, or mutate production Redis circuit breaker state | SBX-02, SBX-03 |
| N3 | Allow unauthenticated callers to access `/admin/metrics/overview`, `/admin/logs`, or `/admin/routes` | OBS-01, OBS-02, OBS-03 |
| N4 | Emit permissive `Access-Control-Allow-Origin` headers when `CORS_ALLOWED_ORIGINS` is unset or when the request `Origin` is not in the allowlist | CORS-01 |

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| `GET /admin/metrics/overview` | test | Requires `ADMIN_API_KEY`, validates `window` (`24h`|`7d`|`30d`) or `from`/`to` (RFC3339, max 90d), and returns aggregated KPIs, P50/P95 latency, spend-vs-budget summary, provider/model/status breakdowns, and time-bucketed timeseries from `telemetry_events`, `api_keys`, and `budget_usage` |
| `GET /admin/logs` | test | Requires `ADMIN_API_KEY`, validates pagination (`limit` 1..200 default 50, `offset` >= 0) and filters (`api_key_id`, `provider`, `model`, `status`, `pii_action`, `request_id`, `from`, `to`), and returns privacy-safe `telemetry_events` metadata ordered by `created_at DESC` |
| `GET /admin/routes` | test | Requires `ADMIN_API_KEY`, returns configured fallback chains, sanitized target metadata (zero provider API keys or URL credentials), and live per-provider Redis circuit breaker state (`closed`, `open`, `half-open`, failure count, cooldown) |
| `POST /sandbox/chat/completions` | test | Public when `SANDBOX_ENABLED=true` (`404` when disabled), enforces per-IP and global RPM rate limits (`429` + `Retry-After`), executes exclusively against Mock Providers with an isolated circuit breaker, supports latency/`429`/`500` injection, fallback toggle, real `internal/pii` (`off`|`block`|`redact`), and both JSON and SSE streaming with `X-Gateway-*` headers |
| CORS HTTP middleware (`CORS_ALLOWED_ORIGINS`) | test | Disabled by default when unset; when configured, handles preflight `OPTIONS`, sets `Vary: Origin`, validates allowlisted origins, and exposes `X-Request-Id`, `X-Gateway-*`, `X-RateLimit-*`, and `Retry-After` headers |

## Assumptions & Open Questions

| Assumption | Chosen default | Rationale | Confirmed |
| --- | --- | --- | --- |
| Telemetry storage table name | Query existing `telemetry_events` table (migration `005`) plus new read indexes in migration `006` | `telemetry_events` is the canonical privacy-safe request log table created in Spec 010 | y |
| Sandbox default state | `SANDBOX_ENABLED=false` by default; `SANDBOX_RATE_LIMIT_IP_RPM=20`, `SANDBOX_RATE_LIMIT_GLOBAL_RPM=120`, `SANDBOX_MAX_INJECTED_LATENCY=2000ms` | Fail-closed by default in production deployments while trivial to enable in showcase environments | y |
| Sandbox circuit breaker isolation | Dedicated in-memory circuit breaker scoped to Sandbox requests | Prevents public Sandbox fault injection from tripping production Redis circuit breakers or requiring Redis | y |
| CORS default state | `CORS_ALLOWED_ORIGINS=""` (no CORS headers emitted) | Safe default when gateway is called server-to-server; opt-in for browser frontends | y |

Open questions: none.

## Answers

- **Q1 (Observability source table)**: "Query existing `telemetry_events`, `api_keys`, and `budget_usage` tables and add idempotent indexes via embedded migration `006_add_observability_indexes.sql`." -> OBS-01, OBS-02
- **Q2 (Sandbox isolation & controls)**: "Sandbox must be toggleable via `SANDBOX_ENABLED`, strictly Mock-Provider-only with dedicated per-IP and global rate limits, capped latency injection, `429`/`500` fault injection, isolated circuit breaker + fallback, real PII guardrail (`off`|`block`|`redact`), and non-streaming + SSE support." -> SBX-01, SBX-02, SBX-03, SBX-04
- **Q3 (CORS configuration)**: "Support comma-separated `CORS_ALLOWED_ORIGINS` via stdlib HTTP middleware with safe unset default and exposed `X-Gateway-*` / `X-RateLimit-*` headers." -> CORS-01

## User Stories

### US-1: Operational Metrics & Spend Visibility
As a platform operator, I want `GET /admin/metrics/overview` to return aggregated request volume, error/fallback rates, P50/P95 latency, USD spend vs. monthly key budgets, breakdowns, and timeseries so that the dashboard can render real-time health and cost charts.

### US-2: Privacy-Safe Request Log Search
As a platform operator, I want `GET /admin/logs` to paginate and filter request telemetry by key, provider, model, status, PII action, request ID, and date window without ever exposing raw PII or prompts so that I can troubleshoot incidents safely.

### US-3: Live Route & Circuit Breaker Inspection
As a platform operator, I want `GET /admin/routes` to show configured fallback chains and live Redis circuit breaker states per provider so that I can see degraded upstreams immediately without risking secret exposure.

### US-4: Interactive Public Sandbox & Frontend CORS
As an evaluator visiting the showcase dashboard, I want to send interactive test prompts to `POST /sandbox/chat/completions` from the browser with fault injection, fallback, PII policies, and SSE streaming so that I can experience TokenGate safely without real provider costs or credentials.

---

## Acceptance Criteria

### Admin Observability Endpoints

- **OBS-01** When an authenticated admin requests `GET /admin/metrics/overview`, the gateway SHALL validate `window` (`24h`|`7d`|`30d`, default `24h`) or RFC3339 `from`/`to` (rejecting invalid params, mixed `window`+`from`/`to`, or ranges > 90 days with `400`), reject missing/invalid `ADMIN_API_KEY` with `401`, and return `200 OK` JSON with `window`, `summary` (total requests, cost USD/micro-USD, spend-vs-budget summary, error rate, fallback rate, P50/P95 latency, token totals), `breakdowns` (provider, model, status), and ordered `timeseries` buckets.
- **OBS-02** When an authenticated admin requests `GET /admin/logs`, the gateway SHALL reject missing/invalid `ADMIN_API_KEY` with `401`, validate `limit` (1..200, default 50), `offset` (>= 0), and filters (`api_key_id`, `provider`, `model`, `status`, `pii_action`, `request_id`, `from`, `to`) with `400` on invalid inputs, and return paginated privacy-safe log metadata that never includes raw prompts, completions, API keys, or raw PII values.
- **OBS-03** When an authenticated admin requests `GET /admin/routes`, the gateway SHALL reject missing/invalid `ADMIN_API_KEY` with `401`, and return `200 OK` JSON listing configured routes, fallback chain order, sanitized target metadata (never exposing provider API keys or URL credentials), and live Redis circuit breaker snapshots (`closed`, `open`, `half-open`, failure count, cooldown) per provider.

### Public Sandbox Endpoint

- **SBX-01** When `SANDBOX_ENABLED=false`, `POST /sandbox/chat/completions` SHALL return `404 Not Found` (`sandbox_disabled`); when `SANDBOX_ENABLED=true`, it SHALL enforce dedicated per-IP and global RPM rate limits (returning `429 Too Many Requests` with `Retry-After` and `X-RateLimit-*` headers when exceeded).
- **SBX-02** When `POST /sandbox/chat/completions` executes a valid request, it SHALL route exclusively through Mock Providers and an isolated Sandbox circuit breaker (never invoking real paid providers, never requiring `ADMIN_API_KEY`, and never mutating production budgets or production Redis breaker state), validate simulation bounds (latency capped at `SANDBOX_MAX_INJECTED_LATENCY`, `inject_error` in `0|429|500`, `pii_policy` in `off|block|redact`), and demonstrate fault injection plus fallback on primary failure.
- **SBX-03** When `POST /sandbox/chat/completions` receives prompts containing PII under `off`, `block`, or `redact` modes, it SHALL apply the real `internal/pii` engine (returning `422` for `block`, redacting before reaching the Mock Provider for `redact`) and emit `X-Gateway-PII-Action` and `X-Gateway-PII-Count` without leaking raw PII in error envelopes or redacted responses.
- **SBX-04** When `POST /sandbox/chat/completions` receives `stream: false` or `stream: true`, it SHALL return OpenAI-compatible JSON or SSE (`text/event-stream` ending with `data: [DONE]`) responses accompanied by `X-Request-Id`, `X-Gateway-Mode: sandbox`, `X-Gateway-Provider`, `X-Gateway-Fallback-Count`, `X-Gateway-Skipped-Open`, and `X-Gateway-Circuit-State` headers.

### Configurable CORS Middleware

- **CORS-01** When `CORS_ALLOWED_ORIGINS` is empty, the gateway SHALL emit no `Access-Control-Allow-Origin` header; when configured with comma-separated origins, it SHALL set `Vary: Origin`, allow matching origins with exposed `X-Request-Id`/`X-Gateway-*`/`X-RateLimit-*`/`Retry-After` headers, answer allowed `OPTIONS` preflight requests with `204 No Content`, and deny disallowed origins without emitting `Access-Control-Allow-Origin` (`403` on disallowed preflight).
