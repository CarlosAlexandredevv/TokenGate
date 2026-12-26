# Rate Limiting (RPM/TPM) Specification

**Approved**: 2026-12-26 - user: "pode seguir"

## Problem Statement

TokenGate currently authenticates virtual API keys and enforces model allowlists (`004-virtual-api-keys`), but any valid key can send unlimited requests and tokens per minute to upstream LLM providers. To prevent abuse, noisy-neighbor traffic, and runaway upstream load in Phase 2, the gateway needs atomic per-API-key RPM and TPM rate limiting backed by Redis with optional per-key overrides in PostgreSQL.

## Goals

- [ ] Enforce atomic per-API-key RPM and TPM limits in Redis Lua on `POST /v1/chat/completions` before calling upstream providers.
- [ ] Allow optional per-key `rpm_limit` and `tpm_limit` overrides on `POST /admin/keys` persisted in PostgreSQL, falling back to `DEFAULT_RPM_LIMIT` and `DEFAULT_TPM_LIMIT` env defaults.
- [ ] Reconcile TPM after upstream completion using actual `usage.total_tokens` and refund reserved prompt tokens when upstream execution fails.
- [ ] Return OpenAI-compatible `429` error responses with `Retry-After` and `X-RateLimit-*` headers, while failing open with structured error logs if Redis is unavailable.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Atomic monthly USD budget enforcement, pricing tables, and 80%/100% alerts | Separated into follow-up spec `007-atomic-budget` to keep each feature focused. |
| Shared per-tenant rate-limit pools across multiple keys (`tenants` table) | Limits are scoped per `key_id` per user decision (Q1). |
| `PATCH /admin/keys/{id}` to edit limits on existing keys | Keys remain create/list/revoke only in this spec. |
| `max_tokens` / `max_completion_tokens` reservation fields | Not part of the current `provider.ChatRequest` contract (Q2). |
| Streaming SSE (`stream: true`) token accounting | Scheduled for the dedicated Phase 2 SSE spec. |
| OpenTelemetry metrics export | Scheduled for the Phase 2 OTel + k6 spec; structured `slog` logs are covered here. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | A request blocked with HTTP `429` reaches an upstream provider, triggers fallback, or records a circuit breaker failure | RL-08 |
| N2 | Concurrent request bursts for the same API key exceed its configured `rpm_limit` | RL-07 |
| N3 | Requests from one API key/tenant consume or affect the RPM/TPM quota of another API key/tenant | RL-07 |
| N4 | Requests rejected before rate limiting (`401` auth, `400`/`413` invalid payload, `403` disallowed model) consume RPM or TPM quota | RL-09 |

## External behavior

| Behavior relied on | Verified by | Evidence |
| --- | --- | --- |
| Redis `EVAL`/`EVALSHA` executes Lua scripts atomically without interleaving commands, and `redis.call("TIME")` returns server `{seconds, microseconds}` | test | Exercised in `app/backend/internal/breaker/breaker_test.go` (2026-12-25) and documented at `https://redis.io/docs/latest/develop/programmability/eval-intro/` |
| PostgreSQL `ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS ... INTEGER CHECK (... > 0)` adds nullable columns without breaking existing rows | doc | `https://www.postgresql.org/docs/current/sql-altertable.html` (checked 2026-12-26) |

## Assumptions & Open Questions

Every ambiguity is resolved or recorded here - nothing is left silently unclear.

Only what no quoted reply settles: defaults proposed for confirmation when approving this spec.

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Rate-limit window algorithm | Fixed 1-minute UTC window (`window = floor(now_ms / 60000)`) stored in a Redis hash `rl:{key_id}:{window}` with `PEXPIRE` of `120000 ms` (2 minutes). | O(1) memory and time, exact `Retry-After` reset calculation, and clean post-response TPM reconciliation/refund against the exact reservation window. | y - Q5 delegated |
| Global default env values | `DEFAULT_RPM_LIMIT` defaults to `60`, `DEFAULT_TPM_LIMIT` defaults to `100000`; both must be positive integers (`>= 1`). | Safe non-zero defaults for local dev and production while rejecting invalid `<= 0` values at startup. | y - Q5 delegated |
| Prompt token estimation formula | Sum `ceil(len(msg.Role + msg.Content) / 4) + 4` across `req.Messages`, minimum `1` token. | Stdlib-only, deterministic, O(N) on payload size, approximates OpenAI ~4 chars/token without pulling a tokenizer dependency (`docs/adr/0001-go-stdlib-first.md`). | y - Q5 delegated |
| RPM retention on upstream failure | Refund reserved prompt TPM tokens when upstream fails, but retain the `1` RPM consumed by the request. | Prevents retry storms against failing upstreams while avoiding charging TPM for uncompleted generations. | y - Q5 delegated |
| TPM floor on reconciliation/refund | Clamp the Redis TPM counter to `>= 0` on reconciliation/refund and ignore updates if the window key already expired. | Prevents negative counters or resurrecting expired Redis keys if an upstream call finishes after window TTL. | y - Q5 delegated |
| Rate-limit HTTP header names and format | OpenAI-style headers on Redis-evaluated responses: `X-RateLimit-Limit-Requests`, `X-RateLimit-Remaining-Requests`, `X-RateLimit-Reset-Requests` (`<N>s`), `X-RateLimit-Limit-Tokens`, `X-RateLimit-Remaining-Tokens`, `X-RateLimit-Reset-Tokens` (`<N>s`), plus `Retry-After` (integer seconds `>= 1`) on `429`. | Standard OpenAI SDK compatibility; reset duration matches `Retry-After` (`ceil(remaining_ms / 1000)`, minimum `1`). | y - Q5 delegated |

**Open questions:** none - all resolved or logged above.

## Answers

- Q1 (Scope and configuration of RPM/TPM limits): "(Recommended) Por API key: rpm_limit e tpm_limit opcionais em POST /admin/keys (nullable no Postgres) com fallback para defaults globais via env" - criteria RL-01, RL-02, RL-03, RL-04, RL-05
- Q2 (TPM accounting strategy): "(Recommended) Pré-voo com estimativa de tokens do prompt + reconciliação pós-resposta com usage.total_tokens real (estorna reserva se upstream falhar)" - criteria RL-06, RL-11, RL-12, RL-13
- Q3 (Behavior when Redis is unavailable): "(Recommended) Fail-open: loga erro estruturado e deixa a requisição seguir (consistente com o circuit breaker)" - criteria RL-14, RL-15
- Q4 (Must never invariants N1-N4): "(Recommended) Confirmo todos os 4 itens (N1 a N4) sem alterações" - criteria RL-07, RL-08, RL-09
- Q5 (Spec approval and 6 proposed defaults): "pode seguir" - Assumptions, criteria RL-01, RL-06, RL-11, RL-12, RL-13, RL-16

## User Stories

### P1: Per-Key Limit Configuration & Admin API ⭐ MVP

**User Story**: As a platform operator, I want to configure global default RPM/TPM limits via environment variables and optional per-key overrides when creating virtual API keys so that each client key receives an appropriate throughput quota.

**Why P1**: Provides the configuration and persistence model required before enforcing limits on live traffic.

**Acceptance Criteria**:

1. **RL-01** WHEN `DEFAULT_RPM_LIMIT` or `DEFAULT_TPM_LIMIT` is unset or blank THEN the system SHALL default them to `60` and `100000` respectively; IF either env var is non-integer, `<= 0`, or `> 2147483647` THEN the system SHALL fail startup with an error naming the env var.
2. **RL-02** WHEN database migrations run at startup THEN the system SHALL apply `002_add_api_key_rate_limits.sql` adding nullable `rpm_limit` and `tpm_limit` integer columns (with `> 0` check constraints) to `api_keys`, preserving existing key rows with `NULL`.
3. **RL-03** WHEN `POST /admin/keys` receives valid optional `rpm_limit` and/or `tpm_limit` positive integers (or omits them / passes `null`) THEN the system SHALL persist those values (or `NULL`) and return `rpm_limit` and `tpm_limit` on `POST /admin/keys`, `GET /admin/keys`, and `POST /admin/keys/{id}/revoke`.
4. **RL-04** IF `POST /admin/keys` receives a non-null `rpm_limit` or `tpm_limit` that is `<= 0` or `> 2147483647` THEN the system SHALL reject the request with HTTP `400`, `type: "invalid_request_error"`, and `code: "invalid_request"`.
5. **RL-05** WHEN resolving effective rate limits for an authenticated API key THEN the system SHALL use the key's `rpm_limit` if non-nil (otherwise `DEFAULT_RPM_LIMIT`) and the key's `tpm_limit` if non-nil (otherwise `DEFAULT_TPM_LIMIT`).

**Independent Test**: Run config tests for default/valid/invalid `DEFAULT_RPM_LIMIT` and `DEFAULT_TPM_LIMIT`, store/migration tests for nullable columns and `CHECK` constraints, and admin handler tests for creating/listing/revoking keys with custom, omitted, and invalid (`0`, `-1`) limits.

---

### P1: Atomic RPM & TPM Enforcement on Chat Completions ⭐ MVP

**User Story**: As a gateway operator, I want `POST /v1/chat/completions` to enforce each API key's RPM and TPM limits atomically in Redis so that abusive or concurrent traffic is rejected before reaching paid upstream providers.

**Why P1**: Core governance protection of Phase 2 and guarantees invariants `N1`–`N4`.

**Acceptance Criteria**:

1. **RL-06** WHEN a valid, authorized `POST /v1/chat/completions` request is evaluated THEN the system SHALL atomically execute a Redis Lua script (using Redis server `TIME` and fixed 1-minute UTC window key `rl:{key_id}:{window}`) that permits the request only when `rpm + 1 <= rpm_limit` AND `tpm + estimated_prompt_tokens <= tpm_limit`, incrementing both counters and setting a `120000 ms` TTL only when both checks pass.
2. **RL-07** WHILE concurrent requests arrive for the same `key_id` or different `key_id`s, the system SHALL isolate counters per `key_id` and SHALL NOT permit more than `rpm_limit` requests for any single `key_id` within a 1-minute window.
3. **RL-08** IF either the RPM or TPM check fails THEN the system SHALL NOT increment either counter, SHALL NOT invoke any upstream provider, fallback chain, or circuit breaker, and SHALL return HTTP `429` with `{"error": {"type": "rate_limit_error", "code": "rate_limit_exceeded", "message": ...}}`, `Retry-After` (integer seconds `>= 1`), and `X-RateLimit-*` headers.
4. **RL-09** IF a `POST /v1/chat/completions` request is rejected by authentication (`401`), JSON decoding/validation (`400`/`413`), or model scope (`403`) THEN the system SHALL NOT evaluate rate limits or consume RPM/TPM quota.
5. **RL-10** WHEN an allowed `POST /v1/chat/completions` request triggers one or more upstream provider fallbacks THEN the system SHALL count the request once against RPM (not once per upstream attempt).

**Independent Test**: Run `ratelimit` tests against `miniredis/v2` verifying atomic RPM+TPM check, all-or-nothing rejection (TPM rejection does not burn RPM), concurrency burst safety, cross-key isolation, and window rollover; run `handler` tests verifying `429` envelope/headers, zero upstream/breaker calls on `429`, zero quota use on `401`/`400`/`403`, and single RPM charge across fallback attempts.

---

### P1: Prompt Token Estimation, Post-Response Reconciliation & Fail-Open Resilience ⭐ MVP

**User Story**: As a client and operator, I want TPM accounting to reflect actual model token usage without penalizing failed upstream calls, and I want the gateway to stay available and observable even if Redis fails.

**Why P1**: Ensures accurate TPM billing/throttling, safe failure recovery, and standard client feedback headers.

**Acceptance Criteria**:

1. **RL-11** The system SHALL estimate pre-flight prompt tokens deterministically as `sum(ceil(len(msg.Role + msg.Content) / 4) + 4)` across `req.Messages` with a minimum of `1` token.
2. **RL-12** WHEN an upstream provider returns a successful `ChatResponse` with positive token usage (`usage.total_tokens > 0`, or `usage.prompt_tokens + usage.completion_tokens > 0`) THEN the system SHALL atomically reconcile the reservation window's TPM counter in Redis by `actual_tokens - estimated_prompt_tokens` if the window key still exists (clamping at `>= 0`); WHEN a successful `ChatResponse` omits or reports non-positive token usage THEN the system SHALL retain the `estimated_prompt_tokens` reservation without refunding it.
3. **RL-13** IF upstream execution fails (provider error, timeout, client cancellation, or all providers unavailable) THEN the system SHALL atomically subtract `estimated_prompt_tokens` from the reservation window's TPM counter (if the window key still exists, clamped at `>= 0`) while keeping the request's RPM increment intact.
4. **RL-14** IF Redis is unavailable or returns an error during pre-flight evaluation THEN the system SHALL log a structured error (without plaintext API keys or prompt content) and fail open by forwarding the request without `X-RateLimit-*` headers.
5. **RL-15** IF Redis returns an error during post-response TPM reconciliation or refund THEN the system SHALL log a structured error without altering or failing the HTTP response already decided for the client.
6. **RL-16** WHEN rate-limit evaluation succeeds via Redis THEN the system SHALL set `X-RateLimit-Limit-Requests`, `X-RateLimit-Remaining-Requests`, `X-RateLimit-Reset-Requests`, `X-RateLimit-Limit-Tokens`, `X-RateLimit-Remaining-Tokens`, and `X-RateLimit-Reset-Tokens` on the HTTP response, and WHEN rejecting with `429` THEN the system SHALL log a structured warning with `request_id`, `tenant_id`, `key_id`, `key_prefix`, `model`, `limit_dimension` (`"rpm"` or `"tpm"`), and `retry_after_sec`.

**Independent Test**: Run `ratelimit` tests verifying prompt estimation edge cases, positive/negative reconciliation delta, clamping at `0`, expired-window no-op, failure refund keeping RPM, and fail-open on closed `miniredis`; run `handler` tests verifying `X-RateLimit-*` headers on `200` and `429`, omission on fail-open, non-fatal reconciliation error, and structured warning logs without key/prompt leakage.

---

## Sources

- `README.md` - Phase 2 roadmap (`RPM/TPM rate limiting`)
- `docs/specs/STATE.md` - `AD-001` (`go-redis/v9`) and `AD-002` (`pgx/v5` + embedded migrations)
- `docs/adr/0001-go-stdlib-first.md` - stdlib-first dependency constraint
- `app/backend/internal/breaker/breaker.go` - Redis Lua + `TIME` clock and fail-open pattern
- `app/backend/internal/apikey/apikey.go` - existing virtual API key schema and admin contract
- `app/backend/internal/handler/chat.go` - existing request pipeline and error envelope format
