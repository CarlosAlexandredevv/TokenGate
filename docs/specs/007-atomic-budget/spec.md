# Atomic Monthly Budget Enforcement Specification

**Approved**: 2026-12-26 - user: "sim"

## Problem Statement

TokenGate now limits request and token throughput per minute (`006-rate-limiting`), but a valid API key can still spend an unbounded amount of money across a billing cycle. To enforce cost governance in Phase 2 without introducing database row locks on the hot path, the gateway needs atomic per-API-key monthly USD budget checks in Redis (integer microdollars via Lua), versioned per-model pricing in PostgreSQL, single-shot 80% soft-limit alerts, 100% hard-limit blocking (`402`), and durable reconciliation with PostgreSQL.

## Goals

- [ ] Enforce atomic per-API-key monthly USD budgets in Redis Lua using integer microdollars (`1 USD = 1_000_000 micro_usd`) before calling upstream providers.
- [ ] Persist versioned per-model pricing (`model_pricing`), optional per-key budget overrides (`api_keys`), and reconciled monthly spend (`budget_usage`) in PostgreSQL via embedded migration `003`.
- [ ] Fire an 80% soft-limit alert at most once per `(key_id, YYYY-MM)` UTC cycle via structured `WARN` log and `X-Budget-Warning` header, and block at 100% with HTTP `402 budget_exceeded`.
- [ ] Fail closed (`503 budget_unavailable`) on Redis failure for budgeted keys and rehydrate Redis state from PostgreSQL `budget_usage` on cache miss.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Email, Slack, or webhook delivery for 80% soft-limit alerts | Deferred to the async telemetry worker / notification spec; this spec records the event once per cycle via log, header, and DB timestamp. |
| Shared per-tenant budget pools across multiple keys (`tenants` table) | Budgets are scoped per `key_id` per user decision (Q1). |
| Admin CRUD endpoints for `model_pricing` or `PATCH /admin/keys/{id}` | Prices are seeded via migration (with env fallback); key lifecycle remains create/list/revoke only. |
| Streaming SSE (`stream: true`) token and cost accounting | Deferred to the dedicated Phase 2 SSE spec. |
| OpenTelemetry metrics export and billing dashboard UI | Deferred to the OTel+k6 spec and Phase 3 Next.js dashboard. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | A request blocked with HTTP `402 budget_exceeded` reaches an upstream provider, triggers fallback, or records a circuit breaker failure | BUD-09 |
| N2 | Concurrent pre-flight admissions/reservations for the same API key never exceed its monthly budget cap (integer microdollar arithmetic only, zero `float64` balance tracking; in-flight reconciliation of actual prompt + completion tokens may overshoot, after which subsequent requests receive `402`) | BUD-08 |
| N3 | The 80% soft-limit warning fires more than once for the same `key_id` within the same `YYYY-MM` UTC billing cycle, even under concurrent requests | BUD-13 |
| N4 | Requests rejected before budget evaluation (`401`, `400`, `413`, `403`, `429`) or failed upstream calls debit spend from the monthly budget | BUD-10, BUD-12 |
| N5 | A Redis restart or key eviction silently resets monthly spend already persisted in PostgreSQL `budget_usage` | BUD-14 |

## External behavior

| Behavior relied on | Verified by | Evidence |
| --- | --- | --- |
| Redis `EVAL`/`EVALSHA` executes Lua scripts atomically without interleaving commands, `redis.call("TIME")` returns server `{seconds, microseconds}`, and `HSETNX` writes a hash field only when absent | test | Exercised in `app/backend/internal/ratelimit/limiter_test.go` and documented at `https://redis.io/docs/latest/develop/programmability/eval-intro/` and `https://redis.io/docs/latest/commands/hsetnx/` |
| PostgreSQL `INSERT ... ON CONFLICT (key_id, billing_month) DO UPDATE` atomically increments monthly spend and sets `soft_limit_alerted_at` once via `COALESCE` | doc | `https://www.postgresql.org/docs/current/sql-insert.html` (checked 2026-12-26) |
| PostgreSQL `ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS ... BIGINT CHECK (... > 0)` adds a nullable column without breaking existing rows | doc | `https://www.postgresql.org/docs/current/sql-altertable.html` (checked 2026-12-26) |

## Assumptions & Open Questions

Every ambiguity is resolved or recorded here - nothing is left silently unclear.

Only what no quoted reply settles: low-stakes defaults proposed for confirmation when approving this spec.

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Budget field name & unit on Admin API and env | `monthly_budget_micro_usd` (`*int64`, `1..9_000_000_000_000`) on `POST /admin/keys`, `GET /admin/keys`, `POST /admin/keys/{id}/revoke`, and `DEFAULT_MONTHLY_BUDGET_MICRO_USD` (`0` = unlimited) in env. | Exact integer representation in JSON, Go, PostgreSQL `BIGINT`, and Redis Lua with zero floating-point rounding drift (`$1.00 = 1_000_000`; `$9M` ceiling keeps Redis Lua 5.1 IEEE-754 integers exact). | y - Q6 delegated |
| Seeded `model_pricing` rows and env fallback prices | Migration `003` seeds `mock` (`0`/`0` micro-USD per 1M), `gpt-4o-mini` (`150000`/`600000`), `gpt-4o` (`2500000`/`10000000`), and `gpt-4.1-mini` (`400000`/`1600000`); `DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M` and `DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M` default to `1000000`/`3000000` (`$1`/`$3` per 1M) for unlisted models. | Covers built-in mock (`$0`) and common OpenAI models out of the box while giving unlisted models a safe, non-zero fallback cost instead of silent `$0` spend. | y - Q6 delegated |
| Cost rounding rule | `ceil((tokens * price_micro_usd_per_1m) / 1_000_000)` computed separately for prompt tokens and completion tokens in integer arithmetic (summed for total cost). | Guarantees any positive token count on a positive price charges at least `1` microdollar and avoids `float64` drift. | y - Q6 delegated |
| Pricing lookup model key & cache | Look up active row (`effective_from <= now`, latest first) by `res.Response.Model` (falling back to `req.Model` if response model is empty) for reconciliation, and by `req.Model` for pre-flight estimation; cache pricing in memory for `60s` with fallback to env defaults. | Avoids a PostgreSQL query on every hot-path request while reflecting DB pricing updates within one minute. | y - Q6 delegated |
| Budget response headers and Redis key TTL | Redis hash `budget:{key_id}:{YYYY-MM}` uses a `35-day` TTL (`3024000s`); evaluated responses include `X-Budget-Limit-Micro-USD`, `X-Budget-Remaining-Micro-USD`, `X-Budget-Billing-Month`, plus `X-Budget-Warning: soft_limit_reached` when the 80% threshold is crossed for the first time. | Matches `X-RateLimit-*` convention from `006-rate-limiting` and keeps keys alive past month end for in-flight reconciliation. | y - Q6 delegated |
| Missing/zero upstream usage on successful response | When a `200` response omits or reports zero `usage`, retain the pre-flight `reserved_micro_usd` estimate in both Redis and PostgreSQL `budget_usage`. | Mirrors `006-rate-limiting` (`RL-12`) so unmetered successful responses are not treated as free. | y - Q6 delegated |
| Refund behavior on upstream failure / client cancellation | Refund the full `reserved_micro_usd` in Redis (clamped at `>= 0`) and do not write a spend increment to PostgreSQL `budget_usage`. | Enforces `N4` — failed upstream calls never charge the tenant's monthly budget. | y - Q6 delegated |
| Soft-limit threshold precision | Trigger when `spent_micro_usd * 5 >= budget_micro_usd * 4` (exact integer check for `>= 80%`). | Eliminates float division rounding edge cases near 80%. | y - Q6 delegated |

**Open questions:** none - all resolved or logged above.

## Answers

- Q1 (Scope and configuration of budget): "recomendacoes, gostei" (accepted: per-API-key `key_id` scope, nullable column in `api_keys` exposed on `POST /admin/keys`, optional global env fallback; `0`/unset means unlimited) - criteria BUD-01, BUD-02, BUD-03, BUD-04, BUD-05
- Q2 (Per-model pricing table): "recomendacoes, gostei" (accepted: versioned `model_pricing` table in PostgreSQL via migration `003`, seeded for `mock` and common OpenAI models, env fallback for unlisted models) - criteria BUD-02, BUD-06
- Q3 (Hard-limit status and Redis failure policy): "recomendacoes, gostei" (accepted: HTTP `402 Payment Required` with `type: "insufficient_quota"`, `code: "budget_exceeded"`; fail-closed `503 Service Unavailable` with `code: "budget_unavailable"` on Redis failure for budgeted keys) - criteria BUD-09, BUD-15
- Q4 (Soft-limit 80% and Redis/PostgreSQL reconciliation): "recomendacoes, gostei" (accepted: single-shot 80% soft-limit per `YYYY-MM` UTC via Redis atomic flag + `WARN` log + `X-Budget-Warning` header; pre-flight reserve in Redis Lua, post-response reconcile to Redis and PostgreSQL `budget_usage`, rehydrate from PostgreSQL on Redis cache miss) - criteria BUD-07, BUD-11, BUD-12, BUD-13, BUD-14
- Q5 (Must never invariants N1-N5): "recomendacoes, gostei" (accepted all 5 invariants without changes) - criteria BUD-08, BUD-09, BUD-10, BUD-12, BUD-13, BUD-14
- Q6 (Spec approval and 8 proposed defaults): "pode seguir" - Assumptions, criteria BUD-01, BUD-03, BUD-06, BUD-07, BUD-11, BUD-12, BUD-13
- Q7 (R2 narrowing N2 and BUD-08 to pre-flight admissions/reservations): "sim" - Must never N2, criterion BUD-08

## User Stories

### P1: Budget Configuration, Pricing Table & Persistence ⭐ MVP

**User Story**: As a platform operator, I want to configure optional monthly USD budgets per API key (with an optional global default) and maintain versioned per-model pricing in PostgreSQL so that cost enforcement has accurate, auditable inputs.

**Why P1**: Provides the configuration, pricing, and durable storage schema required before enforcing budgets on live traffic.

**Acceptance Criteria**:

1. **BUD-01** WHEN `DEFAULT_MONTHLY_BUDGET_MICRO_USD` is unset or blank THEN the system SHALL default it to `0` (unlimited), and WHEN `DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M` or `DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M` is unset or blank THEN the system SHALL default them to `1000000` and `3000000` respectively; IF any of those env vars is non-integer, `< 0`, or exceeds `9000000000000` (for budget) or `1000000000` (for prices) THEN the system SHALL fail startup with an error naming the env var.
2. **BUD-02** WHEN database migrations run at startup THEN the system SHALL apply `003_add_atomic_budget.sql` creating nullable `api_keys.monthly_budget_micro_usd` (`BIGINT CHECK (monthly_budget_micro_usd IS NULL OR monthly_budget_micro_usd > 0)`), versioned `model_pricing` (seeded with `mock`, `gpt-4o-mini`, `gpt-4o`, and `gpt-4.1-mini`), and `budget_usage` (`PRIMARY KEY (key_id, billing_month)`, `spent_micro_usd BIGINT NOT NULL DEFAULT 0 CHECK (spent_micro_usd >= 0)`, `soft_limit_alerted_at TIMESTAMPTZ`), preserving existing `api_keys` rows with `NULL`.
3. **BUD-03** WHEN `POST /admin/keys` receives a valid optional `monthly_budget_micro_usd` (`1..9000000000000`) or omits it / passes `null` THEN the system SHALL persist the value (or `NULL`) and return `monthly_budget_micro_usd` on `POST /admin/keys`, `GET /admin/keys`, and `POST /admin/keys/{id}/revoke`.
4. **BUD-04** IF `POST /admin/keys` receives a non-null `monthly_budget_micro_usd` that is `<= 0` or `> 9000000000000` THEN the system SHALL reject the request with HTTP `400`, `type: "invalid_request_error"`, and `code: "invalid_request"`.
5. **BUD-05** WHEN resolving the effective monthly budget for an authenticated API key THEN the system SHALL use the key's `monthly_budget_micro_usd` if non-nil, otherwise `DEFAULT_MONTHLY_BUDGET_MICRO_USD`; WHEN the effective budget is `0` THEN the system SHALL bypass budget enforcement for that request.
6. **BUD-06** WHEN resolving per-model prices THEN the system SHALL select the active `model_pricing` row with the latest `effective_from <= now` matching the model name (cached in memory for up to `60s`), falling back to `DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M` and `DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M` if no row exists or if the pricing table is temporarily unreadable, and computing integer cost as `ceil((tokens * price_micro_usd_per_1m) / 1000000)` per direction (prompt and completion).

**Independent Test**: Run config tests for defaults/bounds/invalid values, store/migration tests verifying schema, `CHECK` constraints, and seed rows, admin handler tests for create/list/revoke with valid, omitted, and invalid (`0`, `-1`, overflow) budgets, and pricing unit tests verifying versioned selection, fallback, cache TTL, and ceiling integer math.

---

### P1: Atomic Budget Enforcement & Hard-Limit Blocking ⭐ MVP

**User Story**: As a gateway operator, I want `POST /v1/chat/completions` to enforce each API key's monthly budget atomically in Redis using integer microdollars so that concurrent bursts never overshoot the configured cap.

**Why P1**: Core cost governance guarantee enforcing invariants `N1`, `N2`, and `N4`.

**Acceptance Criteria**:

1. **BUD-07** WHEN a valid, authorized, rate-limit-permitted `POST /v1/chat/completions` request arrives for a key with an effective budget `> 0` THEN the system SHALL compute `estimated_prompt_cost_micro_usd` from the estimated prompt tokens and resolved input price, and execute a Redis Lua script (using Redis server `TIME` to determine `YYYY-MM` UTC and hash key `budget:{key_id}:{YYYY-MM}`) that permits the request only when `spent_micro_usd + estimated_prompt_cost_micro_usd <= budget_micro_usd`, atomically incrementing `spent_micro_usd` and setting a `3024000s` (35-day) TTL only when permitted.
2. **BUD-08** WHILE concurrent requests arrive for the same `key_id` or different `key_id`s, the system SHALL isolate budget hashes per `key_id` and SHALL NOT admit pre-flight reservations whose cumulative microdollars within a billing month exceed `budget_micro_usd` (post-response reconciliation of actual prompt + completion tokens for already-admitted requests may overshoot, after which subsequent requests return `402`).
3. **BUD-09** IF `spent_micro_usd + estimated_prompt_cost_micro_usd > budget_micro_usd` THEN the system SHALL NOT increment `spent_micro_usd`, SHALL NOT invoke any upstream provider, fallback chain, or circuit breaker, and SHALL return HTTP `402` with `{"error": {"type": "insufficient_quota", "code": "budget_exceeded", "message": ...}}` and `X-Budget-Limit-Micro-USD`, `X-Budget-Remaining-Micro-USD`, and `X-Budget-Billing-Month` headers.
4. **BUD-10** IF a `POST /v1/chat/completions` request is rejected before budget evaluation (`401` auth, `400`/`413` invalid payload, `403` disallowed model, or `429` rate limit) THEN the system SHALL NOT evaluate budget enforcement or debit `spent_micro_usd`.

**Independent Test**: Run `budget` tests against `miniredis/v2` verifying atomic check-and-reserve, exact boundary equality (`spent + est == budget` allowed, `+1` denied), concurrent burst safety with integer-only math, cross-key isolation, and `YYYY-MM` rollover; run `handler` tests verifying `402` envelope/headers, zero upstream/breaker calls on `402`, and zero budget usage on `401`/`400`/`413`/`403`/`429`.

---

### P1: Reconciliation, Single-Shot Soft-Limit Alert, Rehydration & Fail-Closed Resilience ⭐ MVP

**User Story**: As a platform operator, I want actual token costs reconciled to both Redis and PostgreSQL, an 80% warning fired exactly once per billing cycle, Redis state rehydrated after restarts, and fail-closed protection when Redis is down.

**Why P1**: Delivers durable accounting, alerting accuracy, and hard safety under dependency failures (`N3`, `N4`, `N5`).

**Acceptance Criteria**:

1. **BUD-11** WHEN an upstream provider returns a successful `ChatResponse` with positive token usage (`prompt_tokens > 0` or `completion_tokens > 0`) THEN the system SHALL compute `actual_cost_micro_usd` using the resolved model's input and output prices, atomically reconcile Redis `budget:{key_id}:{YYYY-MM}` by `delta = actual_cost_micro_usd - reserved_micro_usd` (clamped at `>= 0`), and persist the confirmed spend (`actual_cost_micro_usd`) to PostgreSQL `budget_usage`; WHEN a successful `ChatResponse` omits or reports zero usage THEN the system SHALL retain `reserved_micro_usd` in Redis and persist `reserved_micro_usd` to PostgreSQL `budget_usage`.
2. **BUD-12** IF upstream execution fails (provider error, timeout, client cancellation, or all providers unavailable) THEN the system SHALL atomically subtract `reserved_micro_usd` from Redis `budget:{key_id}:{YYYY-MM}` (if the key exists, clamped at `>= 0`) and SHALL NOT increment PostgreSQL `budget_usage`.
3. **BUD-13** WHEN a reservation or reconciliation leaves `spent_micro_usd * 5 >= budget_micro_usd * 4` (`>= 80%`) and the soft-limit flag `soft_limit_alerted` has not yet been set for `(key_id, YYYY-MM)` THEN the system SHALL atomically set `soft_limit_alerted = 1` in Redis via Lua (preventing duplicate alerts under concurrency), record `soft_limit_alerted_at` in PostgreSQL `budget_usage` using `COALESCE`, emit a single structured `WARN` log (`budget_soft_limit_reached`) containing `request_id`, `tenant_id`, `key_id`, `key_prefix`, `billing_month`, `spent_micro_usd`, and `budget_micro_usd`, and set `X-Budget-Warning: soft_limit_reached` on that HTTP response; subsequent requests in the same month SHALL NOT re-emit the warning log or header.
4. **BUD-14** IF the Redis hash `budget:{key_id}:{YYYY-MM}` is missing before pre-flight evaluation (e.g., after Redis restart or eviction) THEN the system SHALL read the persisted `spent_micro_usd` and `soft_limit_alerted_at` from PostgreSQL `budget_usage` for `(key_id, YYYY-MM)` and hydrate Redis using `HSETNX` (never overwriting newer concurrent increments) before running the Lua reservation; IF PostgreSQL fails during rehydration THEN the system SHALL fail closed with HTTP `503` and `code: "budget_unavailable"`.
5. **BUD-15** IF Redis is unavailable or returns an error during pre-flight budget check for a key with effective budget `> 0` THEN the system SHALL log a structured error (without plaintext API keys or prompt content), SHALL NOT invoke any upstream provider, and SHALL return HTTP `503` with `{"error": {"type": "server_error", "code": "budget_unavailable", "message": "budget service is unavailable"}}`.
6. **BUD-16** IF Redis or PostgreSQL returns an error during post-response reconciliation or refund THEN the system SHALL log a structured error (without plaintext API keys or prompt content) without altering or failing the HTTP response already decided for the client.

**Independent Test**: Run `budget` tests verifying positive/negative reconciliation delta, clamping at `0`, zero-usage retention, refund on failure, single-shot 80% soft-limit under concurrent requests, `HSETNX` rehydration from PostgreSQL after Redis flush/miss, and fail-closed error return on closed Redis / failing DB; run `handler` tests verifying `X-Budget-*` and single-shot `X-Budget-Warning` headers, `503 budget_unavailable` with zero upstream calls, and non-fatal post-response reconciliation errors with structured logs.

---

## Sources

- `README.md` - Phase 2 roadmap (`atomic monthly budget enforcement (Lua)`, soft-limit 80%, hard-limit 100%, versioned per-model pricing table)
- `docs/specs/STATE.md` - `AD-001` (`go-redis/v9`) and `AD-002` (`pgx/v5` + embedded migrations)
- `docs/adr/0001-go-stdlib-first.md` - stdlib-first dependency constraint
- `app/backend/internal/ratelimit/limiter.go` - existing Redis Lua + server `TIME` pattern
- `app/backend/internal/apikey/apikey.go` - existing virtual API key schema and admin contract
- `app/backend/internal/handler/chat.go` - existing request pipeline and error envelope format
