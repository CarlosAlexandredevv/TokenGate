# Virtual API Keys Specification

**Approved**: 2026-12-26 - user: "Sim"

## Problem Statement

Today `POST /v1/chat/completions` accepts unauthenticated requests with no tenant identity, no model-level access scope, and no way to revoke callers. Before exposing real upstream providers or enforcing per-tenant rate limits, budgets, and telemetry, TokenGate needs PostgreSQL-backed virtual API keys (`sk-gw-...`) stored solely as cryptographic hashes, with admin provisioning/revocation endpoints and fail-closed authentication middleware.

## Goals

- [ ] Provision, list, and revoke tenant-scoped virtual API keys (`sk-gw-...`) backed by PostgreSQL, exposing each plaintext key exactly once at creation and storing only its SHA-256 hash.
- [ ] Enforce fail-closed Bearer authentication and `allowed_models` scoping on `POST /v1/chat/completions`, keeping `GET /healthz` public.
- [ ] Keep every secret (`sk-gw-...`, `key_hash`, `ADMIN_API_KEY`) out of logs, error responses, and post-creation reads.
- [ ] Prove every auth rule, scoping rule, revocation transition, fail-closed DB failure, and admin boundary with automated tests.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| `tenants` table and tenant CRUD | Deferred to Phase 2; `api_keys.tenant_id` holds the tenant identifier string for now. |
| RPM/TPM rate limiting and monthly USD budget enforcement | Phase 2 governance features using Redis Lua scripts. |
| Dynamic fallback routes stored in PostgreSQL | Separate follow-up slice once the DB layer lands. |
| Redis caching of validated API keys | Direct indexed PostgreSQL lookup gives immediate revocation with zero stale-cache risk; revisit after Phase 2 `k6` benchmark if needed. |
| Hard deletion of revoked API keys | Keys transition one-way `active` -> `revoked` to preserve audit history. |
| Separate admin CLI binary (`cmd/keys`) | Admin HTTP endpoints protected by `ADMIN_API_KEY` cover Phase 1 provisioning and revocation. |
| Optional auth bypass flag for `POST /v1/chat/completions` | Auth is always required on `/v1/chat/completions` (fail-closed) to prevent accidental unauthenticated exposure. |
| Next.js dashboard UI for key management | Scheduled for Phase 3. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Plaintext virtual API key (`sk-gw-...`) is persisted in PostgreSQL, returned after initial creation, or written to logs/error messages | KEY-01, KEY-03, KEY-04, OBS-01 |
| N2 | Missing, malformed, unknown, revoked, or expired virtual API key reaches any upstream provider | AUTH-01, AUTH-02, AUTH-03 |
| N3 | Key with restricted `allowed_models` invokes a model outside its scope | AUTH-04 |
| N4 | PostgreSQL unavailability during authentication fails open or bypasses auth | AUTH-05 |
| N5 | Request without a valid `ADMIN_API_KEY` creates, lists, or revokes virtual API keys | ADM-01, ADM-02 |

## External behavior

| Behavior relied on | Verified by | Evidence |
| --- | --- | --- |
| `pgxpool.ParseConfig` / `NewWithConfig` returns an error on unreachable database or failed query rather than silent stale data | doc | `https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool` (checked 2026-12-25) |
| PostgreSQL `UNIQUE` constraint on `key_hash` atomically rejects duplicate key hashes across concurrent inserts | doc | `https://www.postgresql.org/docs/16/ddl-constraints.html#DDL-CONSTRAINTS-UNIQUE-CONSTRAINTS` (checked 2026-12-25) |
| Go `crypto/subtle.ConstantTimeCompare` compares byte slices in constant time without leaking prefix matches on `ADMIN_API_KEY` | doc | `https://pkg.go.dev/crypto/subtle` (checked 2026-12-25) |

## Assumptions & Open Questions

Only what no quoted reply settles: low-stakes defaults to confirm when approving `spec.md`.

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Key format and prefix | `sk-gw-` followed by 32 random bytes from `crypto/rand` encoded with `base64.RawURLEncoding` (43 chars); `key_prefix` stores the first 12 characters (e.g. `sk-gw-ab12CD`). | 256 bits of entropy makes fast SHA-256 lookup safe against brute-force while remaining URL-safe and identifiable in logs/UI. | y - Q7 delegated |
| `ADMIN_API_KEY` startup rule | Required non-empty env var on gateway startup; compared with `crypto/subtle.ConstantTimeCompare` against `Authorization: Bearer <token>` on `/admin/keys*`. | Fail-fast at startup avoids accidentally running admin routes with an empty secret. | y - Q7 delegated |
| `allowed_models` semantics | Empty slice or `["*"]` allows any model; any other non-empty list requires an exact case-sensitive match against trimmed `req.Model`. Duplicates are normalized away; empty/whitespace-only entries are rejected (`400`). | Matches OpenAI-compatible exact model names without wildcards complexity in Phase 1. | y - Q7 delegated |
| `expires_at` input format | Optional RFC3339 timestamp (`null` = never expires); if supplied in the past on creation, return `400 invalid_request`. | Prevents creating already-expired keys by mistake while keeping expiry optional. | y - Q7 delegated |
| Key status listing order & filtering | `GET /admin/keys` returns all keys (active and revoked) ordered by `created_at DESC`, with optional `?tenant_id=` exact filter; never returns `key_hash` or plaintext key. | Simple, predictable listing for Phase 1 without pagination ceremony. | y - Q7 delegated |
| Startup migration behavior | Embedded SQL creates `schema_migrations` and applies pending migrations in version order inside a transaction; startup fails if DB is unreachable or migration fails. | Guarantees schema matches code before accepting traffic, with no external migration CLI. | y - Q7 delegated |

**Open questions:** none - all resolved or logged above.

## Answers

- Q1 (Admin endpoints for provisioning/revocation): "sim" (confirmed recommended: `POST /admin/keys`, `GET /admin/keys`, `POST /admin/keys/{id}/revoke` protected by `ADMIN_API_KEY`, returning plaintext `sk-gw-...` once on create) - criteria KEY-01, KEY-03, KEY-04, KEY-05, KEY-06, ADM-01, ADM-02
- Q2 (PostgreSQL driver & migrations): "sim" (confirmed recommended: `github.com/jackc/pgx/v5` `pgxpool` + embedded SQL migrations applied idempotently at startup via `schema_migrations`) - AD-002, criteria CFG-01, KEY-01
- Q3 (Auth requirement & DB outage behavior): "sim" (confirmed recommended: `POST /v1/chat/completions` always requires `Authorization: Bearer sk-gw-...`, `401` on invalid/revoked/expired, `403` on disallowed model, fail-closed `503 auth_unavailable` when PG is unavailable, `GET /healthz` stays public) - criteria AUTH-01, AUTH-02, AUTH-03, AUTH-04, AUTH-05, AUTH-06
- Q4 (Hot-path lookup without Redis cache): "sim" (confirmed recommended: direct indexed PostgreSQL lookup by `key_hash` with no Redis cache in Phase 1) - Out of Scope, criteria AUTH-02, AUTH-03
- Q5 (Minimal `api_keys` schema & SHA-256 hashing): "sim" (confirmed recommended: `api_keys` with `id`, `tenant_id`, `name`, `key_prefix`, `key_hash` UNIQUE SHA-256 hex, `allowed_models TEXT[]`, `status` `active`/`revoked`, `created_at`, `revoked_at`, `expires_at`) - criteria KEY-01, KEY-02, KEY-06, KEY-07
- Q6 (Must-never invariants N1–N5): "sim" (confirmed N1–N5) - criteria KEY-01, KEY-03, KEY-04, AUTH-01, AUTH-02, AUTH-03, AUTH-04, AUTH-05, ADM-01, ADM-02, OBS-01
- Q7 (Spec approval & 6 default details): "ok" - Assumptions, criteria CFG-01, ADM-01, KEY-01, KEY-02, KEY-03, AUTH-04
- Q8 (KEY-02 bounds from R3 & tasks approval): "Sim" - criteria KEY-02, tasks.md

## User Stories

### P1: Key Provisioning, Listing, and Revocation ⭐ MVP

**User Story**: As a platform operator, I want to create, list, and revoke virtual API keys via protected admin endpoints so that tenants can authenticate without ever exposing provider API keys or storing plaintext tokens.

**Why P1**: Unblocks multi-tenant authentication and establishes the first PostgreSQL persistence layer.

**Acceptance Criteria**:

1. **CFG-01** The system SHALL reject startup with a descriptive error if `ADMIN_API_KEY` is missing or whitespace-only, or if PostgreSQL is unreachable or embedded migrations fail to apply (never logging `ADMIN_API_KEY` or raw `DATABASE_URL`).
2. **ADM-01** IF a request to `POST /admin/keys`, `GET /admin/keys`, or `POST /admin/keys/{id}/revoke` lacks an `Authorization: Bearer <token>` header matching `ADMIN_API_KEY` in constant time THEN the system SHALL return HTTP `401` with `error.type: "authentication_error"` and `error.code: "invalid_admin_key"`.
3. **ADM-02** The system SHALL NOT expose key creation, listing, or revocation on any unauthenticated endpoint.
4. **KEY-01** WHEN an authorized `POST /admin/keys` request provides valid fields THEN the system SHALL generate a `sk-gw-` key using `crypto/rand` (32 random bytes), persist only its lowercase hex SHA-256 `key_hash` (enforced `UNIQUE` in PostgreSQL), `key_prefix`, `tenant_id`, `name`, `allowed_models`, `status: "active"`, `created_at`, and optional `expires_at`, and return HTTP `201` including the plaintext `api_key` exactly once alongside the metadata (excluding `key_hash`).
5. **KEY-02** IF `POST /admin/keys` contains invalid JSON, trailing JSON, missing/blank `tenant_id` or `name`, `tenant_id` or `name` exceeding `128` bytes, more than `100` entries in `allowed_models`, empty/blank or `> 128`-byte elements in `allowed_models`, or an `expires_at` that is empty/non-RFC3339 or not strictly in the future THEN the system SHALL return HTTP `400` with `error.type: "invalid_request_error"` and `error.code: "invalid_request"`.
6. **KEY-03** WHEN an authorized `GET /admin/keys` request succeeds THEN the system SHALL return HTTP `200` with keys ordered by `created_at DESC` (filtered by exact `tenant_id` when `?tenant_id=` is non-empty), containing metadata only and never returning plaintext `api_key` or `key_hash`.
7. **KEY-04** WHEN any key read or revocation response is returned THEN the system SHALL omit both plaintext `api_key` and `key_hash`.
8. **KEY-05** IF `POST /admin/keys/{id}/revoke` targets an unknown key ID THEN the system SHALL return HTTP `404` with `error.type: "invalid_request_error"` and `error.code: "api_key_not_found"`.
9. **KEY-06** WHEN an authorized `POST /admin/keys/{id}/revoke` targets an active key THEN the system SHALL atomically transition `status` from `"active"` to `"revoked"` and set `revoked_at` to the current UTC timestamp, returning HTTP `200` with the updated metadata; calling revoke again on an already-revoked key SHALL return HTTP `200` without changing `revoked_at`.
10. **KEY-07** IF `POST /admin/keys`, `GET /admin/keys`, or `POST /admin/keys/{id}/revoke` fails because PostgreSQL is unavailable THEN the system SHALL return HTTP `503` with `error.type: "server_error"` and `error.code: "storage_unavailable"`.
11. **KEY-08** IF an admin request body exceeds `1 MiB` THEN the system SHALL return HTTP `413` with `error.type: "invalid_request_error"` and `error.code: "request_too_large"`.

**Independent Test**: Call `POST /admin/keys` with and without `ADMIN_API_KEY`; inspect PostgreSQL row to verify only `key_hash` is stored; call `GET /admin/keys` and verify neither `api_key` nor `key_hash` is returned; call `POST /admin/keys/{id}/revoke` twice and confirm idempotent `200` and preserved `revoked_at`.

---

### P1: Fail-Closed Request Authentication & Model Scoping ⭐ MVP

**User Story**: As a platform operator, I want every `POST /v1/chat/completions` call authenticated against active virtual API keys and restricted to the key's allowed models so that unauthorized or out-of-scope traffic never reaches upstream providers.

**Why P1**: Core security boundary before adding real upstream providers.

**Acceptance Criteria**:

1. **AUTH-01** IF `POST /v1/chat/completions` lacks an `Authorization: Bearer <key>` header or has an empty/malformed Bearer value THEN the system SHALL return HTTP `401` with `error.type: "authentication_error"` and `error.code: "invalid_api_key"` without calling any upstream provider.
2. **AUTH-02** WHEN `POST /v1/chat/completions` presents a Bearer key THEN the system SHALL hash it with SHA-256 and look up the matching row by `key_hash` in PostgreSQL; IF no row matches THEN the system SHALL return HTTP `401` with `error.type: "authentication_error"` and `error.code: "invalid_api_key"` without calling any upstream provider.
3. **AUTH-03** IF the matched key has `status == "revoked"` OR a non-null `expires_at <= now` THEN the system SHALL return HTTP `401` with `error.type: "authentication_error"` and `error.code: "api_key_revoked"` (for revoked) or `"api_key_expired"` (for expired) without calling any upstream provider.
4. **AUTH-04** WHEN an active, non-expired key specifies a non-empty `allowed_models` list that does not contain `"*"` AND does not contain the request's trimmed `model` THEN the system SHALL return HTTP `403` with `error.type: "permission_error"` and `error.code: "model_not_allowed"` without calling any upstream provider.
5. **AUTH-05** IF PostgreSQL returns an error or times out while validating a key on `POST /v1/chat/completions` THEN the system SHALL fail closed by returning HTTP `503` with `error.type: "server_error"` and `error.code: "auth_unavailable"` without calling any upstream provider.
6. **AUTH-06** The system SHALL keep `GET /healthz` public (HTTP `200`, no `Authorization` header required).

**Independent Test**: Issue requests to `POST /v1/chat/completions` with no header, wrong key, revoked key, expired key, disallowed model, allowed model, and stopped/unreachable PostgreSQL; assert HTTP status codes, error envelopes, and that the mock provider call count remains `0` on every rejection.

---

### P2: Auth Observability Without Secret Leakage

**User Story**: As an operator investigating access issues or usage, I want structured logs on chat and admin requests to include tenant and key identifiers without ever leaking secret tokens or hashes.

**Why P2**: Essential operational visibility for multi-tenant debugging while upholding N1.

**Acceptance Criteria**:

1. **OBS-01** WHEN `POST /v1/chat/completions` authenticates a key THEN structured `slog` output SHALL include `tenant_id`, `key_id`, and `key_prefix`, and SHALL NEVER contain the plaintext `sk-gw-...` key, the `key_hash`, or `ADMIN_API_KEY` on any log level (including errors on invalid/revoked/expired keys or admin requests).

**Independent Test**: Capture `slog` JSON output across valid key, invalid key, revoked key, admin create, and admin auth failure flows; assert `tenant_id`/`key_id`/`key_prefix` appear on authenticated chat logs and assert plaintext `sk-gw-...`, `key_hash`, and `ADMIN_API_KEY` never appear in any log line.

---

## Sources

- `README.md` (Phase 1 Roadmap: Virtual API keys — hashing, scopes, revocation)
- `AGENTS.md` (Security rules: virtual API keys stored as cryptographic hashes only; never log or persist plaintext keys)
- `docs/adr/0001-go-stdlib-first.md` (stdlib-first; add PostgreSQL driver only for real need)
- `docs/specs/STATE.md` (`AD-002`: `github.com/jackc/pgx/v5` + embedded migrations)
- `app/backend/internal/handler/chat.go` (existing error envelope, `X-Request-Id`, `1 MiB` body limit, structured `slog` fields)
- `app/backend/internal/config/config.go` (existing env validation and URL redaction conventions)
