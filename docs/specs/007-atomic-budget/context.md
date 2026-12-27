# Atomic Monthly Budget Context

**Gathered:** 2026-12-26
**Spec:** `docs/specs/007-atomic-budget/spec.md`
**Status:** Ready for spec review

---

## Feature Boundary

Atomic per-API-key monthly USD budget enforcement on `POST /v1/chat/completions`, backed by integer microdollar arithmetic in Redis Lua scripts, versioned per-model pricing in PostgreSQL (`model_pricing`), single-shot 80% soft-limit warnings per billing cycle (`YYYY-MM` UTC), 100% hard-limit blocking (`402 Payment Required`), and PostgreSQL reconciliation/rehydration (`budget_usage`).

---

## Implementation Decisions

### Scope & Configuration (Q1)

- Budgets are scoped per virtual API key (`key_id`), matching `006-rate-limiting`.
- `api_keys` gains an optional nullable `monthly_budget_micro_usd` (`BIGINT`) column exposed as `monthly_budget_usd` (or microdollar equivalent — see spec Assumptions) on `POST /admin/keys`, `GET /admin/keys`, and `POST /admin/keys/{id}/revoke`.
- When a key's budget is `null`/omitted, the gateway falls back to `DEFAULT_MONTHLY_BUDGET_USD`; if both are unset/`0`, the key has no monthly budget cap.

### Per-Model Pricing (Q2)

- Versioned `model_pricing` table in PostgreSQL (migration `003`), ordered by `effective_from`, storing input and output prices per 1M tokens in integer microdollars (`BIGINT`).
- Seeded by migration for `mock` and common OpenAI models.
- Unlisted models use explicit env fallback prices (`DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M`, `DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M`).

### Hard-Limit Status & Redis Failure Policy (Q3)

- Hard-limit enforcement (100% spent/reserved) returns HTTP `402 Payment Required` with `type: "insufficient_quota"` and `code: "budget_exceeded"`.
- For keys with an active budget cap, Redis failure during pre-flight budget check fails **closed** with HTTP `503 Service Unavailable`, `type: "server_error"`, and `code: "budget_unavailable"` to prevent unbounded spend.

### Soft-Limit (80%) & Redis ↔ PostgreSQL Reconciliation (Q4)

- Soft-limit (80% of monthly budget) fires at most **once** per `(key_id, billing_month)` UTC cycle via an atomic flag in Redis, emitting a structured `WARN` log (`budget_soft_limit_reached`) and setting `X-Budget-Warning: soft_limit_reached` on the response (no email/webhook delivery in this spec).
- Pre-flight reserves estimated prompt cost in Redis via Lua; post-response reconciles `actual_cost - reserved_cost` in Redis and persists the reconciled spend delta (and `soft_limit_alerted_at`) to PostgreSQL `budget_usage`.
- On Redis cache miss (restart/eviction), the gateway hydrates the current month's spend and soft-limit flag from PostgreSQL `budget_usage` before evaluating the Lua reservation.

### Non-Negotiable Invariants / Must Never (Q5)

- Confirmed all five invariants (`N1`–`N5`): `402`-blocked requests never call upstream/fallback/breaker; concurrent bursts never exceed the monthly cap (integer microdollars, zero `float64` balance math); soft-limit fires at most once per key per month; pre-budget rejections (`401`/`400`/`413`/`403`/`429`) and upstream failures never debit budget; Redis restart/eviction never silently resets reconciled PostgreSQL spend.

### Agent's Discretion

- Low-stakes technical defaults (microdollar JSON representation, exact pricing seed values, default env fallback prices, ceiling rounding formula, Redis key TTL, and response header names) are listed in `spec.md` Assumptions & Open Questions for confirmation at spec approval.

### Declined / Undiscussed Gray Areas → Assumptions

- None declined.

---

## Specific References

- Existing TokenGate Redis Lua + `TIME` pattern in `app/backend/internal/ratelimit/limiter.go` and `app/backend/internal/breaker/breaker.go`.
- Existing embedded migration runner in `app/backend/internal/store/`.
- Roadmap description in `README.md` (soft-limit at 80% once per billing cycle, hard-limit at 100%, Redis Lua + PostgreSQL reconciliation, versioned per-model pricing table).

---

## Deferred Ideas

- Email / webhook notifications for 80% soft-limit alerts → async telemetry worker / notification spec.
- Shared per-tenant budget pools across multiple keys (`tenants` table CRUD) → future enhancement.
- Admin CRUD endpoints for `model_pricing` and `PATCH /admin/keys/{id}` → future enhancement.
- Streaming SSE (`stream: true`) cost accounting → dedicated Phase 2 SSE spec.
- Historical billing reports / dashboard charts → Phase 3 Next.js dashboard.
