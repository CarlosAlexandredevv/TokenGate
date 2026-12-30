# Next.js Observability & Management Dashboard Specification

**Approved**: 2026-12-30 - user: "Sim"

## Problem Statement

TokenGate exposes a complete admin API (`/admin/metrics/overview`, `/admin/logs`, `/admin/routes`, `/admin/keys`) backed by PostgreSQL, Redis, and the async telemetry worker, yet operators have no web interface to monitor traffic health, cost vs. budget, circuit breaker state, privacy-safe request logs, or virtual API keys. Operators currently have to assemble `curl` commands with `ADMIN_API_KEY` to inspect production state. This spec delivers the Phase 3 Next.js dashboard inside `app/frontend/` using a secure BFF proxy so the admin secret never reaches the browser.

## Goals

- [ ] Ship an English-language Next.js App Router dashboard under `app/frontend/` covering Overview, Logs, Routes & Circuit Breakers, and API Keys.
- [ ] Keep `ADMIN_API_KEY` strictly server-side behind Next.js BFF Route Handlers and an encrypted `HttpOnly` session cookie.
- [ ] Provide dark-first operational UI with a working light-mode toggle across desktop, tablet, and mobile viewports (`1440px`, `1280px`, `768px`, `390px`).
- [ ] Cover every client-side formatting, validation, query-building, and BFF auth/proxy rule with automated unit tests named after requirement IDs, plus a CI job in `.github/workflows/ci.yml`.

## Out of Scope

| Feature | Reason |
| --- | --- |
| Interactive Public Sandbox UI (`/sandbox`) | Deferred to Spec 015 per user decision (Q5); Spec 014 focuses strictly on the 4 admin views. |
| Placeholder "Sandbox" navigation link | Explicitly excluded per user decision (Q5). |
| Multi-user RBAC / OAuth / SSO login | The gateway uses a single `ADMIN_API_KEY`; multi-user identity is outside this phase. |
| Editing routes or resetting production circuit breakers | `GET /admin/routes` is read-only (Spec 013). |
| Public demo deployment / Dockerfiles / IaC | Deferred to a later Phase 3 deployment spec after Specs 014 and 015. |
| Editing existing `api_keys` fields (beyond create and revoke) | The gateway exposes only `GET /admin/keys`, `POST /admin/keys`, and `POST /admin/keys/{id}/revoke`. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Expose `ADMIN_API_KEY` in client JavaScript bundles, HTML, `localStorage`, `sessionStorage`, URL query strings, response bodies, or readable cookies | DAUTH-01, DAUTH-02 |
| N2 | Persist, log, or re-display a plaintext virtual API key (`sk-gw-...`) after the one-time creation modal closes | DKEY-03 |
| N3 | Render raw prompts, completions, key hashes, provider API keys, or raw PII anywhere in the UI or client state | DLOG-03, DRTE-02 |
| N4 | Revoke a virtual API key without an explicit confirmation step from the operator | DKEY-04 |
| N5 | Leave a stale session cookie active or display cached admin data after the gateway returns `401 Unauthorized` or after sign-out | DAUTH-04, DAUTH-05 |

## External behavior

| Behavior relied on | Verified by | Evidence |
| --- | --- | --- |
| `GET /admin/routes` returns `200` with sanitized targets and live breaker snapshots when `Authorization: Bearer <ADMIN_API_KEY>` is valid, and `401` (`invalid_admin_key`) when missing or invalid | test | `app/backend/internal/handler/observability_sandbox_test.go` (Spec 013) |
| `GET /admin/metrics/overview` validates `window` (`24h`, `7d`, `30d`) or RFC3339 `from`/`to` (max 90d), returns `200` with `window`, `summary` (including `budget_summary`), `breakdowns`, and `timeseries`, and returns `401` on invalid admin key, `503` (`storage_unavailable`) when `reader == nil`, or `500` (`internal_error`) on query error | test | `app/backend/internal/handler/observability_sandbox_test.go` (Spec 013; `503`/`500` per `app/backend/internal/handler/admin_observability.go:93-104`, not directly tested in `observability_sandbox_test.go`) |
| `GET /admin/logs` validates `limit` (1..200), `offset` (0..100000), `api_key_id`, `provider`, `model`, `status` (code or `2xx`–`5xx`), `pii_action` (`none`, `off`, `blocked`, `redacted`), `request_id`, `from`, `to`, and returns privacy-safe `LogEntry` pages ordered by `created_at DESC` | test | `app/backend/internal/handler/observability_sandbox_test.go` (Spec 013) |
| `GET /admin/keys` returns `{ data: Record[] }` (optionally filtered by `tenant_id`) with `key_prefix` and never `key_hash` | test | `app/backend/internal/handler/admin_test.go` (Spec 004) |
| `POST /admin/keys` validates `tenant_id`, `name`, `allowed_models`, `rpm_limit`, `tpm_limit`, `monthly_budget_micro_usd`, `pii_policy`, `expires_at`, returns `201` with `api_key` shown once, or `400`/`503` error envelope | test | `app/backend/internal/handler/admin_test.go` (Specs 004, 006, 007, 008) |
| `POST /admin/keys/{id}/revoke` is idempotent, preserves `revoked_at`, returns `200` with updated record (no secrets), or `404` (`api_key_not_found`) | test | `app/backend/internal/handler/admin_test.go` (Spec 004) |
| `GET /healthz` returns gateway health status without authentication | test | `app/backend/internal/handler/health_test.go` (Spec 001) |

## Assumptions & Open Questions

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Package manager and test runner for `app/frontend/` | `npm` with Vitest (unit/component/BFF tests) and ESLint + `next build` | `npm` ships with Node 22 and needs no extra setup in GitHub Actions; Vitest runs fast and prints requirement-ID test names for `check_proofs.py` | y - default (override if pnpm preferred) |
| Gateway URL configuration | Server-only env var `GATEWAY_INTERNAL_URL` (default `http://localhost:8080`) | Only Next.js server/BFF calls the Go gateway, so browser CORS is not needed for admin views | y - follows Q1 BFF choice |
| Session cookie sealing secret | Server-only env var `SESSION_SECRET` (min 32 bytes in production; fail-closed if missing in `production`, ephemeral CSPRNG secret in local dev with warning) | Keeps the cookie stateless and encrypted with `AES-256-GCM` without adding Redis or DB dependencies to Next.js | y - follows Q1 BFF choice |
| Overview refresh behavior | Manual Refresh button + window switcher (`24h`, `7d`, `30d`), optional 30s auto-refresh toggle off by default | Keeps admin query load predictable while allowing live monitoring when desired | y - standard operational default |
| Responsive layout & overflow | Desktop-first (`1440px`, `1280px`), tablet (`768px`), mobile (`390px`) with collapsible sidebar drawer and horizontally scrollable tables | Ensures usability at every common viewport without clipping metrics or controls | y - standard dashboard default |
| Session lifetime | 8 hours (`Max-Age=28800`), `HttpOnly`, `SameSite=Lax`, `Secure` when `NODE_ENV=production` and HTTPS | Balances operator convenience with short-lived admin access | y - standard operational default |

**Open questions:** none - all blocking decisions answered in `## Answers`; confirm `## Must never` rows N1-N5 and assumptions when approving.

## Answers

- Q1 (Admin auth strategy): "(Recommended) Tela de login com ADMIN_API_KEY via proxy BFF no Next.js e cookie HttpOnly (a chave não fica exposta no browser)" - criteria DAUTH-01, DAUTH-02, DAUTH-03, DAUTH-04, DAUTH-05, N1, N5
- Q2 (UI language): "(Recommended) Inglês (alinhado ao README, contratos da API e portfólio técnico)" - criteria DSHELL-01
- Q3 (Visual direction & theme): "(Recommended) Dark mode operacional com toggle para light (estilo Linear/Vercel/Grafana moderno)" - criteria DSHELL-02
- Q4 (API keys management scope): "(Recommended) Listar (com filtro tenant_id), criar (exibindo sk-gw-... uma única vez com botão copiar) e revogar com confirmação" - criteria DKEY-01, DKEY-02, DKEY-03, DKEY-04, DKEY-05, N2, N4
- Q5 (Sandbox navigation placeholder): "(Recommended) Foco nas 4 áreas admin (Overview, Logs, Routes/Breakers, API Keys); a Spec 015 adiciona o Sandbox" - criteria DSHELL-01, Out of Scope

## Implicit-Requirement Dimensions Sweep

| Dimension | Resolution |
| --- | --- |
| Input validation & bounds | Covered by `DAUTH-01` (non-empty key), `DLOG-02` (filter validation & pagination bounds), `DKEY-02` (create form validation matching gateway limits) |
| Failure / partial-failure states | Covered by `DAUTH-03` (gateway unreachable), `DOVW-03`, `DLOG-04`, `DRTE-03`, `DKEY-05` (explicit error banners + retry, distinct from empty states) |
| Idempotency / retry / duplicate handling | Covered by `DKEY-04` (disable confirm button while revoking; backend revoke is idempotent) |
| Auth boundaries & rate limits | Covered by `DAUTH-01` to `DAUTH-06` (BFF cookie gate, server-side key verification, `401` redirect) |
| Concurrency / ordering | Covered by `DOVW-01` (ordered timeseries, stale-response guard on window switch) and `DLOG-01` (ordered `created_at DESC`) |
| Data lifecycle / expiry | Covered by `DAUTH-02` (8h session expiry) and `DKEY-03` (one-time plaintext key cleared on modal close) |
| Observability | N/A for new telemetry pipeline - dashboard consumes existing `GET /admin/*` endpoints and forwards `X-Request-Id` on BFF responses |
| External-dependency failure | Covered by `DAUTH-03` and `DRTE-02` (`unavailable: true` circuit breaker snapshot badge) |
| State-transition integrity | Covered by `DKEY-04` (active -> revoked transition only after confirmation; revoked keys cannot be revoked again) |

## User Stories

### P1: Secure BFF Authentication & App Shell ⭐ MVP

**User Story**: As a platform operator, I want to sign in with `ADMIN_API_KEY` through a server-side BFF and navigate between the 4 admin views in an English dark-first dashboard with a light-mode toggle so that the admin secret never reaches the browser.

**Why P1**: Every admin screen depends on authenticated BFF access, the navigation shell, and consistent theme/state handling.

**Acceptance Criteria**:

1. **DAUTH-01** WHEN an operator submits a non-empty `ADMIN_API_KEY` on `/login` THEN `POST /api/auth/login` SHALL verify the key against the gateway (`GET /admin/routes`), reject an empty input with `400` without calling the gateway, and reject a gateway `401` with `401` and an inline error message without setting any session cookie.
2. **DAUTH-02** WHEN the gateway verifies the submitted `ADMIN_API_KEY` with `200` THEN `POST /api/auth/login` SHALL seal the key with `AES-256-GCM` into an `HttpOnly`, `SameSite=Lax`, `Path=/`, `Max-Age=28800` cookie (setting `Secure` when served over HTTPS / production) and return `{ "authenticated": true }` with zero key material in the body, HTML, `localStorage`, `sessionStorage`, or URL.
3. **DAUTH-03** IF the gateway is unreachable or times out during `POST /api/auth/login` THEN the BFF SHALL return `503` with a clear "Gateway unavailable" message without setting a session cookie.
4. **DAUTH-04** WHEN an unauthenticated request hits `/`, `/logs`, `/routes`, `/keys`, or any `/api/admin/*` BFF route THEN the server SHALL redirect page requests to `/login` (`307`/`302`) and return `401` JSON for API proxy requests.
5. **DAUTH-05** WHEN the operator clicks "Sign out" (`POST /api/auth/logout`) OR when any `/api/admin/*` BFF proxy receives `401` from the gateway THEN the app SHALL clear the session cookie immediately, purge in-memory admin query data, and redirect the operator to `/login`.
6. **DAUTH-06** The BFF proxy SHALL allow only the explicit admin endpoint allowlist (`GET /admin/metrics/overview`, `GET /admin/logs`, `GET /admin/routes`, `GET /admin/keys`, `POST /admin/keys`, `POST /admin/keys/{id}/revoke`) and SHALL reject any disallowed method or path segment with `404` or `405` while forwarding `X-Request-Id` back to the client.
7. **DSHELL-01** The dashboard SHALL render all navigation labels, headings, statuses, and messages in English with exactly 4 admin navigation items: Overview (`/`), Logs (`/logs`), Routes (`/routes`), and API Keys (`/keys`), plus a Sign out control and theme toggle.
8. **DSHELL-02** WHEN the operator clicks the theme toggle THEN the dashboard SHALL switch between dark mode (default) and light mode, persist the preference in `localStorage` (`tokengate-theme`), and apply the class without hydration mismatch errors.

**Independent Test**: Open `/` without a cookie (redirects to `/login`), submit an invalid key (inline error, no cookie), submit the valid key (redirects to `/`, cookie is `HttpOnly` and encrypted, key absent from DOM/storage/network body), toggle dark/light theme, then sign out (cookie cleared, redirects to `/login`).

---

### P1: Overview Metrics & Spend Dashboard ⭐ MVP

**User Story**: As a platform operator, I want to view request volume, error and fallback rates, P50/P95 latency, USD spend vs. monthly key budgets, breakdowns, and timeseries charts so that I can assess gateway health and cost at a glance.

**Why P1**: Core observability value proposition of TokenGate's dashboard.

**Acceptance Criteria**:

1. **DOVW-01** WHEN an authenticated operator opens `/` or selects a time window (`24h`, `7d`, `30d`) or clicks "Refresh" THEN the dashboard SHALL call `GET /api/admin/metrics/overview?window=<preset>` (discarding stale out-of-order responses), display KPI cards for total requests, error rate, fallback rate, P50/P95 latency, total tokens, total cost USD, and monthly spend-vs-budget utilization progress, and render ordered timeseries and breakdown charts/tables (`by_provider`, `by_model`, `by_status`).
2. **DOVW-02** WHEN `summary.total_requests` is `0` THEN the dashboard SHALL display zero-value KPIs and an explicit empty-state message ("No telemetry recorded in this window") instead of blank charts or `NaN`/`Infinity`.
3. **DOVW-03** IF `GET /api/admin/metrics/overview` returns a non-`401` error (such as `503` or network failure) THEN the dashboard SHALL render an explicit error state displaying the message and `X-Request-Id` (when present) along with a working "Retry" button.
4. **DOVW-04** The formatting helpers SHALL display micro-USD/USD cost consistently (sub-cent precision up to 6 decimals when `< $0.01`, 2-4 decimals otherwise), percentages with 2 decimals, durations in `ms`, and compact token counts without mutating raw values.

**Independent Test**: Load `/` with populated overview JSON across `24h`/`7d`/`30d`, with empty `total_requests: 0`, and with mocked `503` response; verify KPIs, budget progress bar, empty state, and retry behavior.

---

### P1: Privacy-Safe Request Telemetry Logs ⭐ MVP

**User Story**: As a platform operator, I want to search, filter, and paginate privacy-safe request telemetry logs and inspect metadata details for a single request so that I can debug errors, fallbacks, and PII guardrail actions without ever exposing sensitive data.

**Why P1**: Operators need per-request traceability (`request_id`, error codes, fallback count, PII action/types) directly alongside Overview metrics.

**Acceptance Criteria**:

1. **DLOG-01** WHEN an authenticated operator opens `/logs` THEN the dashboard SHALL fetch `GET /api/admin/logs?limit=50&offset=0`, render entries ordered newest-first in a horizontally scrollable table (timestamp, request ID, provider/model, status badge, outcome, latency/TTFT, tokens, cost USD, fallbacks, PII action badge), and show pagination controls (`Previous` / `Next` plus total count and range).
2. **DLOG-02** WHEN the operator applies or clears filters (`api_key_id`, `provider`, `model`, `status`, `pii_action`, `request_id`, `from`, `to`) or changes page size (`25`, `50`, `100`, `200`) THEN the query builder SHALL validate bounds (`limit` 1..200, valid RFC3339 timestamps with `to >= from`, field length <= 128 bytes), omit empty parameters, reset `offset` to `0` on filter change, and re-query `GET /api/admin/logs`.
3. **DLOG-03** WHEN the operator clicks a log row THEN the dashboard SHALL open a metadata detail drawer showing only the privacy-safe fields from `LogEntry` (including `error_type`, `error_code`, `usage_source`, `fallback_count`, `skipped_open_count`, `pii_entities_count`, `pii_types`, `ttft_ms`) and SHALL never render raw prompts, completions, API keys, or raw PII values even if unexpected extra fields exist in a payload.
4. **DLOG-04** WHEN no logs match the active filters THEN the dashboard SHALL show an empty state with a "Clear filters" action; IF the request fails with a non-`401` error THEN it SHALL show an error banner with `X-Request-Id` and a "Retry" button.

**Independent Test**: Load `/logs`, filter by `status=5xx` and `pii_action=redacted`, paginate forward/backward, open a row detail drawer verifying only allowlisted fields appear, clear filters, and test both empty and `503` error states.

---

### P1: Routes & Live Circuit Breaker View ⭐ MVP

**User Story**: As a platform operator, I want to inspect the configured fallback chain, sanitized provider targets, timeout/breaker policy, and live circuit breaker states (`closed`, `open`, `half-open`, `unavailable`) so that I can spot degraded providers immediately.

**Why P1**: Completes read-only observability of TokenGate's resilience layer.

**Acceptance Criteria**:

1. **DRTE-01** WHEN an authenticated operator opens `/routes` or clicks "Refresh" THEN the dashboard SHALL fetch `GET /api/admin/routes` and render global policy metadata (`attempt_timeout_ms`, `failure_threshold`, `cooldown_ms`, `half_open_max_probes`, `probe_lease_ms`) plus each route's ordered fallback chain showing priority, provider name, type, model, sanitized `base_url`, and whether an API key is configured (`has_api_key` boolean badge only).
2. **DRTE-02** The target card SHALL display the live circuit breaker snapshot badge (`closed`, `open`, `half-open`), failure count vs. threshold, cooldown / `open_until` / `probe_until` timestamps when present, and an explicit "Breaker state unavailable" warning badge WHEN `circuit_breaker.unavailable` is `true`, while never displaying API key secrets or credential-bearing URLs.
3. **DRTE-03** WHEN `routes` or `targets` is empty THEN the dashboard SHALL display an explicit empty state ("No provider routes configured"); IF the request fails with a non-`401` error THEN it SHALL display an error banner with `X-Request-Id` and a "Retry" button.

**Independent Test**: Render `/routes` with targets in `closed`, `open`, `half-open`, and `unavailable` states, verify fallback chain priority order and policy display, and verify zero secret fields render.

---

### P1: Virtual API Key Management ⭐ MVP

**User Story**: As a platform operator, I want to list virtual API keys filtered by tenant, create new keys with governance limits (viewing the `sk-gw-...` secret once), and revoke active keys after confirmation so that I can manage multi-tenant access safely.

**Why P1**: Explicitly requested in Q4 for Spec 014.

**Acceptance Criteria**:

1. **DKEY-01** WHEN an authenticated operator opens `/keys` or applies a `tenant_id` filter THEN the dashboard SHALL call `GET /api/admin/keys` (with `tenant_id` query param when non-empty) and display key metadata (`name`, `tenant_id`, `key_prefix`, `status`, `allowed_models`, `rpm_limit`, `tpm_limit`, monthly budget USD, `pii_policy`, `created_at`, `expires_at`, `revoked_at`) with zero `key_hash` or plaintext secret values.
2. **DKEY-02** WHEN the operator submits the "Create API key" form THEN the form SHALL validate `tenant_id` and `name` (required, trimmed, 1..128 bytes), optional `allowed_models` (comma/newline list, max 100 entries, <= 128 bytes each), optional positive integer `rpm_limit`/`tpm_limit` (1..2147483647), optional monthly budget USD converted accurately to integer micro-USD (1..9000000000000), optional `pii_policy` (`off`, `block`, `redact`), and optional future RFC3339 `expires_at` before sending `POST /api/admin/keys`.
3. **DKEY-03** WHEN `POST /api/admin/keys` succeeds with `201` THEN the dashboard SHALL show a one-time secret modal displaying `api_key` (`sk-gw-...`) with a "Copy key" button and explicit "You will not be able to view this key again" warning, refresh the key list with metadata only, and clear the plaintext `api_key` from React state and memory as soon as the operator closes/dismisses the modal.
4. **DKEY-04** WHEN the operator clicks "Revoke" on an active key THEN the dashboard SHALL open a confirmation dialog naming the key (`name` and `key_prefix`); only after explicit confirmation SHALL it call `POST /api/admin/keys/{id}/revoke` (disabling the button while in flight), update the row to `revoked` with its `revoked_at` timestamp, and hide/disable the "Revoke" action on already-revoked keys.
5. **DKEY-05** WHEN no keys match the list query THEN the dashboard SHALL display an empty state with a "Create API key" CTA; IF list, create, or revoke returns a non-`401` error THEN it SHALL display an actionable inline error message with `X-Request-Id` without losing form inputs on create validation/API errors.

**Independent Test**: List keys, filter by `tenant_id`, test invalid create inputs (blocked client-side), submit a valid create (verify one-time modal + copy + state wipe on close), cancel revoke (no API call), confirm revoke (row becomes `revoked`), and verify `503` error handling.

---

### P2: Optional Auto-Refresh & CI Verification

**User Story**: As a maintainer, I want an optional 30-second auto-refresh toggle on Overview and Routes plus automated frontend checks in GitHub Actions so that operators can watch live state and PRs cannot break the dashboard build.

**Why P2**: Improves operational DX and enforces regression safety without blocking core CRUD/observability flows.

**Acceptance Criteria**:

1. **DREF-01** WHERE the operator enables the "Auto-refresh (30s)" toggle on `/` or `/routes`, the dashboard SHALL re-fetch the active view every 30 seconds, pause polling when toggled off or when the browser tab is hidden (`document.visibilityState === "hidden"`), and clean up timers on unmount.
2. **DCI-01** The CI workflow (`.github/workflows/ci.yml`) SHALL include a `frontend` job running `npm ci`, `npm run lint`, `npm run typecheck`, `npm test`, and `npm run build` with `working-directory: app/frontend`.

---

## Sources

- `docs/specs/STATE.md` - Handoff defining Spec 014 (Next.js observability & management dashboard) and active architectural decisions (`AD-001`–`AD-003`).
- `docs/specs/013-admin-observability-and-sandbox-api/spec.md` - Admin observability endpoint contracts and privacy invariants.
- `docs/adr/0003-monorepo-backend-frontend-layout.md` - Monorepo layout placing the Next.js app in `app/frontend/`.
- `app/backend/internal/analytics/types.go`, `app/backend/internal/apikey/apikey.go`, `app/backend/internal/breaker/inspect.go`, `app/backend/internal/handler/admin.go`, `app/backend/internal/handler/admin_observability.go` - Authoritative backend schemas and validation bounds.
