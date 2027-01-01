# Observability & Management Dashboard Specification

**Status:** Implemented

## Problem Statement

TokenGate's backend now exposes `ADMIN_API_KEY`-protected endpoints for aggregated metrics (`GET /admin/metrics/overview`), privacy-safe telemetry logs (`GET /admin/logs`), route/circuit breaker inspection (`GET /admin/routes`), and virtual API key lifecycle management (`GET/POST /admin/keys`, `POST /admin/keys/{id}/revoke`), but operators lack a web dashboard to monitor gateway health, control spend, inspect traces, and manage virtual keys.

## Goals

- Deliver a Next.js (App Router, TypeScript) dashboard under `app/frontend/` backed by a bespoke vanilla CSS design system.
- Provide four operational views: **Overview (`/`)**, **Logs (`/logs`)**, **API Keys (`/keys`)**, and **Routes & Breakers (`/routes`)**.
- Keep `ADMIN_API_KEY` strictly in browser session memory (`sessionStorage` opt-in), never hardcoded or committed, and never log plaintext virtual keys after one-time creation reveal.
- Provide an explicit, clearly labeled **Demo Preview** data toggle when no live gateway or `ADMIN_API_KEY` is configured, so evaluators can explore all visualizations without backend setup.

## Out of Scope

| Feature | Reason |
| --- | --- |
| End-user OAuth / SSO / RBAC login | Backend authenticates admin routes with `Authorization: Bearer <ADMIN_API_KEY>` (Spec 013). |
| Runtime editing of fallback chains or circuit breaker thresholds | `GET /admin/routes` is read-only (Spec 013). |
| Public Sandbox UI | Covered in Spec 015 (`docs/specs/015-interactive-sandbox-ui/spec.md`). |
| Persisting plaintext virtual API keys in browser storage or URLs | Security rule: virtual keys are shown once on creation and never persisted. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Hardcode, commit, or log `ADMIN_API_KEY` or plaintext virtual API keys (`sk-gw-...`) | DASH-01, KEYS-02 |
| N2 | Persist plaintext virtual API keys in `localStorage`, `sessionStorage`, or URL query parameters | KEYS-02 |
| N3 | Render raw prompts, completions, or raw PII values in the logs table or detail drawer | LOGS-02 |
| N4 | Silently substitute sample/demo data when a live gateway request fails | DASH-04 |

---

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| `/` (Overview) | build + test | Fetches `GET /admin/metrics/overview?window=24h|7d|30d` with Bearer `ADMIN_API_KEY`, renders KPI cards, spend-vs-budget bar, SVG timeseries chart, latency trend, and provider/model/status breakdowns |
| `/logs` (Logs) | build + test | Fetches `GET /admin/logs` with `limit`, `offset`, `request_id`, `provider`, `model`, `status`, `pii_action`, and `api_key_id` filters; renders paginated privacy-safe rows and a metadata-only detail drawer |
| `/keys` (API Keys) | build + test | Lists keys (`GET /admin/keys`), creates virtual keys (`POST /admin/keys`) with a one-time plaintext reveal dialog, and revokes keys (`POST /admin/keys/{id}/revoke`) with confirmation |
| `/routes` (Routes & Breakers) | build + test | Fetches `GET /admin/routes` and renders fallback chain order, sanitized target metadata, policy thresholds, and live circuit breaker states (`closed`, `open`, `half-open`) |
| Session Auth & Demo Mode | build + test | Allows configuring Gateway URL and `ADMIN_API_KEY` in a session drawer; shows explicit error banners on `401`/network failure; allows explicit opt-in Demo Preview mode |

---

## Assumptions & Open Questions

| Assumption | Chosen default | Rationale | Confirmed |
| --- | --- | --- | --- |
| Styling approach | Vanilla CSS custom properties design system in `app/frontend/src/app/globals.css` | Follows `web-app-development` skill and keeps bundle minimal with zero CSS framework lock-in | y |
| Chart rendering | Custom lightweight responsive SVG chart components | Zero heavy charting dependencies, crisp retina rendering, full accessibility and dark-theme control | y |
| Gateway base URL | `NEXT_PUBLIC_GATEWAY_URL` defaulting to `http://localhost:8080`, overridable in Settings drawer | Works seamlessly with local Go gateway and configurable CORS deployments | y |

Open questions: none.

## Answers

- **User request**: "Pode seguir com spec da 14 e 15 e começar a implementar logo em seguida" -> Scope approved for immediate specification and implementation on feature branch `feat/dashboard-and-sandbox-ui`.

---

## Acceptance Criteria

### Shell & Authentication

- **DASH-01** When the user opens any admin route (`/`, `/logs`, `/keys`, `/routes`), the dashboard SHALL read `ADMIN_API_KEY` only from in-memory React state or explicit `sessionStorage` entry, send it as `Authorization: Bearer <key>`, and never print it to console logs or query strings.
- **DASH-02** When the user opens `/` and selects a time window (`24h`, `7d`, `30d`), the Overview page SHALL call `GET /admin/metrics/overview?window=<preset>` and render Total Requests, Total Cost vs. Monthly Budget (`utilization_pct`), Error Rate, Fallback Rate, P50/P95 Latency, Total Tokens, Timeseries chart, and Provider/Model/Status breakdowns.
- **DASH-03** When a live gateway request returns `401`, `5xx`, or a network error, the dashboard SHALL display an explicit error state with a retry button and link to configure credentials, without silently falling back to demo data.
- **DASH-04** When the user explicitly toggles **Demo Preview**, the dashboard SHALL display deterministic sample datasets with a persistent "Demo Preview" banner distinguishing simulated data from live gateway data.

### Privacy-Safe Logs

- **LOGS-01** When the user filters `/logs` by `request_id`, `provider`, `model`, `status`, `pii_action`, or `api_key_id`, or navigates pagination pages, the page SHALL call `GET /admin/logs` with normalized query parameters (`limit`, `offset`) and reflect `pagination.total` and `pagination.has_more`.
- **LOGS-02** When the user selects a log row, the detail drawer SHALL display only the privacy-safe metadata fields defined by `analytics.LogEntry` (`event_id`, `request_id`, `timestamp`, `tenant_id`, `api_key_id`, `api_key_prefix`, `provider`, `model`, `stream`, `status_code`, `outcome`, `error_type`, `error_code`, token counts, cost, latency, `ttft_ms`, fallback counts, `pii_action`, `pii_entities_count`, `pii_types`).

### Virtual API Keys Management

- **KEYS-01** When the user submits the Create API Key form on `/keys`, the dashboard SHALL validate `tenant_id`, `name`, optional `allowed_models`, `rpm_limit`, `tpm_limit`, `monthly_budget_usd` (converted to integer `monthly_budget_micro_usd`), `pii_policy`, and optional future `expires_at`, then POST to `/admin/keys`.
- **KEYS-02** When `POST /admin/keys` succeeds with `201`, the dashboard SHALL display the returned plaintext `api_key` in a one-time modal with a copy action, clear the plaintext from memory when closed, and refresh the key list showing only `key_prefix`.
- **KEYS-03** When the user confirms revoking an active key, the dashboard SHALL call `POST /admin/keys/{id}/revoke` and update the key's status to `revoked` with its `revoked_at` timestamp.

### Routes & Circuit Breakers

- **ROUTES-01** When `/routes` loads, it SHALL call `GET /admin/routes` and render `attempt_timeout_ms`, `circuit_breaker_config`, ordered fallback chain visualization, sanitized target URLs, `has_api_key` indicator, and live circuit breaker snapshots (`closed`, `open`, `half-open`, `failure_count`, `cooldown_ms`, `unavailable`).
