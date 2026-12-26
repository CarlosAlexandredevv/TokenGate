# Rate Limiting (RPM/TPM) Context

**Gathered:** 2026-12-26
**Spec:** `docs/specs/006-rate-limiting/spec.md`
**Status:** Ready for design

---

## Feature Boundary

Per-API-key RPM (Requests Per Minute) and TPM (Tokens Per Minute) rate limiting enforced atomically in Redis (Lua scripts) on `POST /v1/chat/completions`, with optional per-key overrides persisted in PostgreSQL (`api_keys`) and global defaults configured via environment variables. Atomic monthly USD budget enforcement is deferred to spec `007-atomic-budget`.

---

## Implementation Decisions

### Scope & Configuration (Q1)

- Rate limits are scoped per virtual API key (`key_id`), not pooled across keys of the same `tenant_id`.
- `api_keys` gains optional nullable `rpm_limit` and `tpm_limit` columns exposed on `POST /admin/keys` (and returned by key read/create/revoke endpoints).
- When a key's `rpm_limit` or `tpm_limit` is `null`/omitted, the gateway falls back to global environment defaults (`DEFAULT_RPM_LIMIT`, `DEFAULT_TPM_LIMIT`).

### TPM Accounting (Q2)

- Pre-flight check estimates prompt tokens from `req.Messages` and atomically reserves both `1` RPM and `estimated_prompt_tokens` TPM before calling the upstream provider chain.
- After a successful upstream completion, the gateway reconciles the same window's TPM counter with `actual_total_tokens - reserved_prompt_tokens` using `response.Usage.TotalTokens`.
- If upstream execution fails (error, timeout, cancellation, or all providers unavailable), the gateway refunds the reserved prompt tokens in Redis while retaining the RPM count.

### Redis Failure Mode (Q3)

- Fail-open on Redis unavailability during rate limit checks: log a structured error and let the request proceed, matching the resilience policy of the Redis circuit breaker (`003-fallback-and-circuit-breaker`).

### Non-Negotiable Invariants / Must Never (Q4)

- Confirmed all four invariants (`N1`–`N4`): `429`-blocked requests never hit upstream/fallback/breaker; concurrent bursts never exceed `rpm_limit`; keys are strictly isolated; pre-rate-limit rejections (`401`/`400`/`413`/`403`) never consume quota.

### Agent's Discretion

- Low-stakes technical defaults (fixed 1-minute UTC window, prompt token estimation formula, default `DEFAULT_RPM_LIMIT`/`DEFAULT_TPM_LIMIT` values, retaining RPM on upstream failure while refunding TPM, OpenAI-style `X-RateLimit-*` header names/format) are logged in `spec.md` Assumptions & Open Questions for confirmation at spec approval.

### Declined / Undiscussed Gray Areas → Assumptions

- None declined.

---

## Specific References

- OpenAI API rate-limit headers (`Retry-After`, `X-RateLimit-Limit-Requests`, `X-RateLimit-Remaining-Requests`, `X-RateLimit-Reset-Requests`, `X-RateLimit-Limit-Tokens`, `X-RateLimit-Remaining-Tokens`, `X-RateLimit-Reset-Tokens`).
- Existing TokenGate Redis Lua + server `TIME` pattern in `app/backend/internal/breaker/breaker.go`.

---

## Deferred Ideas

- Atomic monthly USD budget enforcement, pricing tables, 80% soft-limit alerts, and 100% hard caps → `007-atomic-budget`.
- Per-tenant shared rate-limit pools and `tenants` table CRUD → future enhancement if multi-key tenant pooling is needed.
- `PATCH /admin/keys/{id}` to mutate limits on existing keys → future enhancement.
