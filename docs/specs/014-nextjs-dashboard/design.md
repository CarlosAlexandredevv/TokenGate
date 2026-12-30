# Next.js Observability & Management Dashboard Design

**Spec**: `docs/specs/014-nextjs-dashboard/spec.md`
**Status**: Approved
**Reviewed**: review.md

---

## Architecture Overview

The dashboard is a standalone Next.js App Router application (TypeScript + CSS Modules + CSS custom properties) under `app/frontend/`. Browsers never communicate directly with the Go gateway for admin operations: every authenticated request passes through Next.js BFF Route Handlers (`/api/auth/*`, `/api/admin/*`) that unseal the `AES-256-GCM` `HttpOnly` session cookie using the Web Crypto API and attach `Authorization: Bearer <ADMIN_API_KEY>` server-side.

```mermaid
sequenceDiagram
    participant B as Browser
    participant MW as Next.js Middleware
    participant BFF as BFF Route Handlers
    participant GW as Go Gateway (GATEWAY_INTERNAL_URL)

    B->>BFF: POST /api/auth/login { apiKey }
    BFF->>GW: GET /admin/routes (Bearer apiKey)
    alt 200 OK
        GW-->>BFF: 200 JSON
        BFF-->>B: 200 { authenticated: true } + Set-Cookie (HttpOnly, AES-256-GCM)
    else 401 Unauthorized
        GW-->>BFF: 401 invalid_admin_key
        BFF-->>B: 401 { error } (no cookie)
    else Timeout / Network Error
        GW-->>BFF: error
        BFF-->>B: 503 { error: "Gateway unavailable" }
    end

    B->>MW: GET /logs
    MW->>MW: Verify cookie unseals + not expired
    alt Invalid / missing session
        MW-->>B: 307 Redirect /login
    else Valid session
        MW-->>B: Render App Shell + LogsPage
    end

    B->>BFF: GET /api/admin/logs?limit=50&offset=0
    BFF->>GW: GET /admin/logs?limit=50&offset=0 (Bearer unsealedKey)
    alt 401 from gateway
        GW-->>BFF: 401
        BFF-->>B: 401 + Clear-Cookie
        B->>B: Purge client data + navigate /login
    else 200 OK
        GW-->>BFF: 200 LogsPage
        BFF->>BFF: sanitizeLogsPage() allowlist
        BFF-->>B: 200 sanitized JSON + X-Request-Id
    end
```

### Visual System

- **Styling**: Vanilla CSS Modules + global design tokens (`src/app/globals.css`), zero Tailwind dependency.
- **Typography**: `Inter` (UI) and `JetBrains Mono` (request IDs, key prefixes, timestamps, costs, latencies, model identifiers) loaded via `next/font/google`, with `font-variant-numeric: tabular-nums`.
- **Theme**: Dark-first (`data-theme="dark"` default) with light toggle (`data-theme="light"`), stored in `localStorage` under `tokengate-theme` and applied via an inline `<head>` bootstrap script before hydration (eliminating flash and hydration mismatch).
- **Palette**: Neutral obsidian/slate surfaces in dark mode (`#0b0d10`, `#12151a`, `#171b22`, `#232934`) and cool paper in light mode (`#f6f7f9`, `#ffffff`, `#e2e8f0`). Primary accent is emerald (`#10b981` / `#059669`); semantic colors are amber (`#f59e0b` for `half-open` / `fallback` / `redacted` / budget >= 80%), rose (`#ef4444` for `open` / errors / `blocked` / budget >= 100%), and sky (`#38bdf8` for tokens/latency series). No purple/violet accents on dark.
- **Charts**: Lightweight responsive custom SVG charts (timeseries area/bar + breakdown horizontal bars + budget utilization progress bar) with zero heavy charting library dependencies and full dark/light token support.
- **Responsive layout**: Collapsible sidebar drawer below `1024px`, fluid KPI grid (`1440px`, `1280px`, `768px`, `390px`), and horizontally scrollable data tables inside card containers.

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| Admin observability schemas | `app/backend/internal/analytics/types.go` | Mirror exact TypeScript types (`OverviewResult`, `LogsPage`, `LogEntry`, `LogsPagination`) and validation constants (`DefaultLogsLimit = 50`, `MaxLogsLimit = 200`, `MaxLogsOffset = 100000`, `MaxFilterFieldBytes = 128`). |
| Virtual API key schemas | `app/backend/internal/apikey/apikey.go` | Mirror `Record`, `CreateResponse`, `ListResponse`, and validation bounds (`MaxFieldBytes = 128`, `MaxAllowedModels = 100`). |
| Circuit breaker snapshot schema | `app/backend/internal/breaker/inspect.go` | Mirror `Snapshot` (`closed`, `open`, `half-open`, `failures`, `failure_threshold`, `cooldown_ms`, `open_until`, `probe_until`, `unavailable`). |
| Budget upper bound | `app/backend/internal/handler/admin.go:273` | Match `MAX_BUDGET_MICRO_USD = 9_000_000_000_000` and `MAX_RATE_LIMIT = 2_147_483_647`. |
| Gateway error envelope | `app/backend/internal/handler/chat.go:439` | Parse `{ error: { type, code, message } }` consistently alongside `X-Request-Id`. |
| Go CI workflow | `.github/workflows/ci.yml` | Add a sibling `frontend` job without modifying the existing `go` job steps. |

### Integration Points

| System | Integration Method |
| --- | --- |
| Go Gateway (`GATEWAY_INTERNAL_URL`, default `http://localhost:8080`) | Server-to-server `fetch` from Next.js Route Handlers with `Authorization: Bearer <unsealedAdminKey>` and explicit timeout (`10s` for login verification, `15s` for admin API proxy). |
| GitHub Actions CI | New `frontend` job in `.github/workflows/ci.yml` running `npm ci`, `npm run lint`, `npm run typecheck`, `npm test`, and `npm run build` in `app/frontend`. |

---

## Components

All business logic (validation, sanitization, formatting, query building, session sealing, proxy allowlisting, auto-refresh scheduling helpers) lives under `src/lib/` so Vitest tests every rule directly.

#### Config & Session (`src/lib/env.ts`, `src/lib/session.ts`)

- **Purpose**: Reads server-only env vars (`GATEWAY_INTERNAL_URL`, `SESSION_SECRET`) and seals/unseals `ADMIN_API_KEY` into an opaque `AES-256-GCM` cookie value using Web Crypto API (`crypto.subtle`).
- **Location**: `app/frontend/src/lib/env.ts`, `app/frontend/src/lib/session.ts`
- **Interfaces**:
  - `getGatewayBaseUrl(): string` - validates URL, strips trailing slash, defaults to `http://localhost:8080`.
  - `getSessionSecretBytes(env?: NodeJS.ProcessEnv): Promise<Uint8Array>` - enforces raw UTF-8 `byteLength >= 32` in `NODE_ENV=production` (throws fail-closed error if missing/short); generates a process-local random 32-byte key once in non-production with a single warning log (never logs the key); derives the exact 32-byte `AES-256-GCM` key via `SHA-256` (`crypto.subtle.digest("SHA-256", rawBytes)`) so 32-byte, 43-char base64, and 64-char hex secrets all work deterministically without `DataError`.
  - `sealSession(apiKey: string, nowMs?: number, secret?: Uint8Array): Promise<string>` - encrypts `{ k: apiKey, exp: nowMs + 28_800_000 }` with random 12-byte IV, returns base64url(`iv || ciphertext || tag`).
  - `unsealSession(token: string | undefined, nowMs?: number, secret?: Uint8Array): Promise<{ apiKey: string; exp: number } | null>` - returns `null` on missing, malformed, tampered, or expired tokens.
  - `shouldUseSecureCookie(req: Request): boolean` - returns `true` when `x-forwarded-proto` is `https`, request URL protocol is `https:`, `FORCE_SECURE_COOKIE === "true"`, or (`NODE_ENV === "production"` and hostname is not `localhost`/`127.0.0.1`).
  - `SESSION_COOKIE_NAME = "tg_admin_session"`, `SESSION_MAX_AGE_SECONDS = 28800`.
- **Dependencies**: Web Crypto API only (zero external crypto packages; works in Edge Middleware, Node Route Handlers, Server Components, and Vitest).
- **Reuses**: none (new frontend boundary).

### BFF Auth & Admin Proxy (`src/lib/proxy.ts`, `src/app/api/**`)

- **Purpose**: Validates login keys, clears cookies on logout/`401`, enforces CSRF same-origin checks and the explicit admin endpoint allowlist, forwards only allowlisted headers/query strings to the Go gateway, strips disallowed fields from responses, disables caching, and propagates `X-Request-Id`.
- **Location**: `app/frontend/src/lib/proxy.ts`, `app/frontend/src/app/api/auth/login/route.ts`, `app/frontend/src/app/api/auth/logout/route.ts`, `app/frontend/src/app/api/admin/[...path]/route.ts`, `app/frontend/src/middleware.ts`, `app/frontend/src/app/(dashboard)/layout.tsx`
- **Interfaces**:
  - `verifySameOriginRequest(req: Request): boolean` - for state-changing `POST` handlers (`login`, `logout`, `keys_create`, `keys_revoke`), validates `Origin` (when present) matches request host/origin (via `x-forwarded-host`/`host` and protocol) AND requires either `X-TokenGate-CSRF: 1` header or `Content-Type: application/json` (rejecting mismatches with `403`).
  - `readBoundedJSON(req: Request, maxBytes: number): Promise<{ ok: true; value: unknown } | { ok: false; status: 400 | 413; error: string }>` - bounds login JSON to `4 KiB` (`400` on malformed JSON, `413` if oversized) and proxy `POST` bodies to `1 MiB` (`1_048_576` bytes, matching Go's `decodeStrictJSON`).
  - `resolveAllowedUpstream(method: string, pathSegments: string[]): { upstreamPath: string; kind: "overview" | "logs" | "routes" | "keys_list" | "keys_create" | "keys_revoke" } | { errorStatus: 404 | 405 }`
    - `GET ["metrics", "overview"]` -> `/admin/metrics/overview`
    - `GET ["logs"]` -> `/admin/logs`
    - `GET ["routes"]` -> `/admin/routes`
    - `GET ["keys"]` -> `/admin/keys`
    - `POST ["keys"]` -> `/admin/keys`
    - `POST ["keys", id, "revoke"]` (where `id !== "." && id !== ".."` and `id` matches `/^[A-Za-z0-9._-]{1,128}$/`) -> `/admin/keys/${encodeURIComponent(id)}/revoke`
    - Known path with wrong method -> `405`; anything else (including `.`, `..`, empty, extra segments) -> `404`.
  - `buildUpstreamHeaders(req: Request, apiKey: string, hasBody: boolean): Headers` - explicit allowlist sending only `Authorization: Bearer <apiKey>`, sanitized `X-Request-Id` (or newly generated UUID), `Accept: application/json`, and `Content-Type: application/json` (when `hasBody`); never forwards inbound `Cookie`, `Authorization`, or arbitrary headers.
  - `handleLoginRequest(req: Request, deps?): Promise<Response>` - verifies `verifySameOriginRequest`, reads bounded JSON (`<= 4 KiB`), rejects empty/whitespace key with `400` without calling the gateway, calls `GET /admin/routes` with `10s` timeout, and fails closed without a cookie on every non-`200` status: `401` on gateway `401`, `503` on network/timeout/gateway `5xx`, `502` on any other non-`200` status. Always sets `Cache-Control: no-store, private`.
  - `handleLogoutRequest(req: Request): Promise<Response>` - verifies `verifySameOriginRequest`, clears `tg_admin_session` (`Max-Age=0`), sets `Cache-Control: no-store, private`, returns `200 { authenticated: false }`.
  - `proxyAdminRequest(req: Request, pathSegments: string[], deps?): Promise<Response>` - sets `Cache-Control: no-store, private` and `X-Request-Id` on every response; validates session cookie (`401` + clear cookie if invalid); validates allowlist (`404`/`405`); validates `verifySameOriginRequest` on `POST` (`403`); caps `POST` body at `1 MiB` (`413`); forwards query string (`new URL(req.url).search`) and `buildUpstreamHeaders` with `15s` `AbortSignal.timeout`; returns `503` on network/timeout; clears cookie on upstream `401`; parses upstream `200`/`201` JSON (returning `502` with `X-Request-Id` if invalid JSON); sanitizes payloads through allowlist sanitizers for all 6 kinds (`overview`, `logs`, `routes`, `keys_list`, `keys_create`, `keys_revoke`).
  - `src/app/api/admin/[...path]/route.ts` - exports `GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, and `OPTIONS`, routing every method through `proxyAdminRequest` so Next.js never short-circuits disallowed methods without `X-Request-Id` and `Cache-Control: no-store, private`.
  - `middleware.ts` - guards `/`, `/logs`, `/routes`, `/keys`: verifies cookie via `unsealSession` (or cookie presence only when `SESSION_SECRET` is unset in non-production dev); redirects invalid/missing sessions to `/login` (`307`); sets `Cache-Control: no-store, private` on protected page responses. Public routes: `/login`, `/api/auth/*`, `/_next/*`, `/favicon.ico`.
  - `src/app/(dashboard)/layout.tsx` - Server Component (`export const dynamic = "force-dynamic"`) that ALWAYS runs full `unsealSession()` against the cookie in the Node runtime and calls `redirect("/login")` on missing, tampered, or expired sessions (closing the dev Edge/Node mismatch gap).
- **Dependencies**: `session.ts`, `env.ts`, `sanitize.ts`.

### Domain Validation, Sanitization & Formatting (`src/lib/types.ts`, `src/lib/sanitize.ts`, `src/lib/format.ts`, `src/lib/logs.ts`, `src/lib/keys.ts`)

- **Purpose**: Pure, unit-tested domain modules enforcing privacy allowlists, exact micro-USD conversion, query parameter validation, and consistent formatting.
- **Location**: `app/frontend/src/lib/`
- **Interfaces**:
  - `sanitizeOverviewResult(raw: unknown): OverviewResult` - strict allowlist copying only `window`, `summary` (including `budget_summary`), `breakdowns` (`by_provider`, `by_model`, `by_status`), and `timeseries` fields of Go `analytics.OverviewResult`.
  - `sanitizeLogEntry(raw: unknown): LogEntry` & `sanitizeLogsPage(raw: unknown): LogsPage` - strict allowlist copying only the 27 fields of Go `analytics.LogEntry` and `LogsPagination`.
  - `sanitizeRoutesResponse(raw: unknown): AdminRoutesResponse` - copies only policy fields, `id`, `pattern`, `fallback_chain`, sanitized target fields (`name`, `type`, `model`, `base_url`, `priority`, `has_api_key`), and `circuit_breaker` snapshot fields.
  - `sanitizeKeyRecord(raw: unknown): APIKeyRecord` & `sanitizeKeysListResponse(raw: unknown): APIKeyListResponse` - copies only public key metadata (never `key_hash`, never `api_key`).
  - `sanitizeCreateKeyResponse(raw: unknown): CreateAPIKeyResponse` - copies `APIKeyRecord` plus `api_key` only for the `201` create response.
  - `formatCostUSD(usd: number): string` - up to 6 decimals when `0 < Math.abs(usd) < 0.01`, 2-4 decimals otherwise (`$0.00` for `0` / non-finite).
  - `formatRatePct(rate: number): string` - formats `0..1` rate as percentage with 2 decimals (e.g., `0.0325` -> `3.25%`).
  - `formatPct(pct: number): string` - formats `0..100+` percentage with 2 decimals (e.g., `82.5` -> `82.50%`).
  - `formatDurationMs(ms: number | null | undefined): string` - formats `ms` (or `—` when null/undefined/non-finite).
  - `formatCompactTokens(n: number): string` - `0`..`999`, `1.2K`, `3.4M`.
  - `formatTimestamp(iso: string | null | undefined): string` - consistent UTC/local readable timestamp (`—` when absent).
  - `buildLogsQuery(filters: LogsFilterState): { ok: true; queryString: string } | { ok: false; fieldErrors: Record<string, string> }` - validates `limit` (1..200), `offset` (0..100000), field lengths (<= 128 bytes using `TextEncoder`), `status` (code 100..599 or `2xx`/`3xx`/`4xx`/`5xx`), `pii_action` (`none`/`off`/`blocked`/`redacted`), RFC3339 `from`/`to` with `to >= from`, omits empty values.
  - `parseUSDToMicroUSD(raw: string): { ok: true; value: number } | { ok: false; error: string }` - exact integer string arithmetic (regex `/^\d+(\.\d{1,6})?$/`, range `1..9_000_000_000_000`).
  - `validateCreateKeyInput(input: CreateKeyFormInput, nowMs?: number): { ok: true; payload: CreateKeyPayload } | { ok: false; fieldErrors: Record<string, string> }` - matches Go `handleCreateAPIKey` bounds exactly.

### Client API Helper (`src/lib/api-client.ts`)

- **Purpose**: Typed browser fetch wrapper for `/api/admin/*` and `/api/auth/logout` that sets `X-TokenGate-CSRF: 1` (and `Content-Type: application/json` on `POST`), parses `{ error: { message, code } }`, attaches `requestId` from `X-Request-Id`, aborts cleanly on `AbortSignal`, and triggers global sign-out + navigation to `/login` on any `401`.
- **Location**: `app/frontend/src/lib/api-client.ts`
- **Interfaces**:
  - `ApiError` class (`status`, `code`, `message`, `requestId`)
  - `apiFetch<T>(url: string, init?: RequestInit & { onUnauthorized?: () => void }): Promise<{ data: T; requestId: string }>`

### UI Shell & Shared Components (`src/components/`)

- **Purpose**: Reusable operational UI primitives matching dark/light design tokens.
- **Location**: `app/frontend/src/components/`
  - `ThemeProvider.tsx` + `ThemeScript.tsx` - manages `tokengate-theme` (`dark` default / `light`), applies `data-theme` before hydration, exposes toggle hook.
  - `AppShell.tsx` - persistent sidebar (brand + 4 links: Overview `/`, Logs `/logs`, Routes `/routes`, API Keys `/keys` + theme toggle + Sign out button), mobile drawer toggle, top page header slot.
  - `AuthBoundary.tsx` - global handler for `401` responses and sign-out: clears React cache/state and calls `window.location.assign("/login")` to discard App Router client cache and prevent `bfcache` leakage.
  - `StateBlocks.tsx` - `LoadingSkeleton`, `EmptyState` (with optional CTA), `ErrorBanner` (displays message, `X-Request-Id` badge, and Retry button).
  - `StatusBadge.tsx` - semantic badges for HTTP status class, circuit breaker state (`closed`, `open`, `half-open`, `unavailable`), key status (`active`, `revoked`), and PII action (`none`, `off`, `blocked`, `redacted`).
  - `AutoRefreshToggle.tsx` - controlled 30s toggle using `useAutoRefresh(enabled, onTick)` that pauses when `document.visibilityState === "hidden"` and clears timers on unmount.
  - `Charts.tsx` - responsive SVG `TimeseriesChart` (requests/errors/cost/latency selector) and `BreakdownBarList` (`by_provider`, `by_model`, `by_status`).

### App Router Pages (`src/app/`)

- `/login` (`src/app/login/page.tsx`) - centered card with password input for `ADMIN_API_KEY`, submit loading state, inline error handling (`400`, `401`, `502`, `503`), zero client-side key persistence.
- `/` (`src/app/(dashboard)/page.tsx`) - Overview view (`OverviewClient.tsx`): window preset switcher (`24h`, `7d`, `30d`), Refresh button, Auto-refresh (30s) toggle, stale-response sequence guard, 7 KPI cards + budget utilization bar, SVG timeseries chart, and 3 breakdown tables/bars.
- `/logs` (`src/app/(dashboard)/logs/page.tsx`) - Logs view (`LogsClient.tsx`): filter bar (`request_id`, `provider`, `model`, `api_key_id`, `status`, `pii_action`, `from`, `to`), page size selector (`25`, `50`, `100`, `200`), horizontally scrollable table, Previous/Next pagination, and slide-over `LogDetailDrawer` rendering allowlisted `LogEntry` fields only.
- `/routes` (`src/app/(dashboard)/routes/page.tsx`) - Routes & Circuit Breakers view (`RoutesClient.tsx`): global policy summary bar, ordered fallback chain cards with priority step connectors, `has_api_key` badge, live circuit breaker snapshot + failure progress + cooldown timestamps + unavailable warning, Refresh + Auto-refresh (30s) toggle.
- `/keys` (`src/app/(dashboard)/keys/page.tsx`) - API Keys view (`KeysClient.tsx`): `tenant_id` filter, table of metadata rows, "Create API key" modal (`CreateKeyModal.tsx`) retaining inputs on validation/API error, one-time secret modal (`OneTimeKeyModal.tsx`) with Copy button + warning + explicit `apiKey = null` wipe on close, and revoke confirmation dialog (`RevokeKeyDialog.tsx`) naming `name` + `key_prefix` and disabling while in flight.

---

## Data Models

TypeScript interfaces in `app/frontend/src/lib/types.ts` mirror Go structs verbatim (`snake_case` JSON field names matching the wire contract without lossy remapping):

- `OverviewResult`, `OverviewWindow`, `OverviewSummary`, `BudgetSummary`, `OverviewBreakdowns`, `ProviderBreakdown`, `ModelBreakdown`, `StatusBreakdown`, `TimeseriesBucket`
- `LogsPage`, `LogsPagination`, `LogEntry`
- `AdminRoutesResponse`, `RouteView`, `RouteTargetWithBreaker`, `CircuitBreakerSnapshot`, `CircuitBreakerSummary`
- `APIKeyRecord`, `APIKeyListResponse`, `CreateAPIKeyResponse`, `CreateKeyPayload`

---

## Error Handling

- **Check order in BFF (`proxyAdminRequest`)**: (1) set `X-Request-Id` and `Cache-Control: no-store, private`, (2) parse/validate session cookie (`401` + clear cookie if invalid), (3) validate route/method allowlist (`404`/`405`, rejecting `.` and `..`), (4) verify same-origin CSRF check on `POST` (`403`), (5) enforce `1 MiB` body cap on `POST` (`413`), (6) forward allowlisted headers + query string to Go gateway with `15s` timeout (`503` on network error/timeout), (7) if upstream returns `401`, clear cookie and return `401`, (8) parse upstream `200`/`201` JSON (`502` if non-JSON/malformed) and sanitize through explicit allowlist sanitizers.
- **Check order in `POST /api/auth/login`**: (1) set `Cache-Control: no-store, private`, (2) verify same-origin CSRF check (`403`), (3) read bounded JSON `<= 4 KiB` (`400` malformed, `413` oversized), (4) reject empty/whitespace key (`400`, no gateway call), (5) call `GET /admin/routes` with `10s` timeout, (6) fail closed with no cookie on any non-`200` status (`401` on `401`, `503` on network/timeout/`5xx`, `502` otherwise).
- **Form submission**: client validates before calling BFF (`POST /api/admin/keys`); server/gateway errors keep user inputs populated in `CreateKeyModal` and show the gateway error message + `X-Request-Id`.
- **Stale responses on Overview**: `requestSeqRef` + `AbortController` ensure only the latest window/refresh response updates UI state (`DOVW-01`).
- **One-time secret lifecycle**: `OneTimeKeyModal` stores the returned `api_key` strictly in ephemeral component state (`useState<string | null>(null)`), never writes to `localStorage`/`sessionStorage`/URL/console, and clears it to `null` inside `handleClose` (triggered by button, backdrop, Escape, or unmount).

---

## Must never

| # | Mechanism |
| --- | --- |
| N1 | `ADMIN_API_KEY` is accepted only in `POST /api/auth/login`, verified server-side, sealed with `AES-256-GCM` (key derived via `SHA-256` from `SESSION_SECRET`) into an `HttpOnly` cookie (`tg_admin_session`) via `session.ts`, and never returned in JSON bodies, HTML, URLs, upstream `Cookie` headers (`buildUpstreamHeaders`), or client storage. Env vars `GATEWAY_INTERNAL_URL` and `SESSION_SECRET` have no `NEXT_PUBLIC_` prefix. |
| N2 | `OneTimeKeyModal` holds `api_key` solely in ephemeral React state cleared to `null` on close/unmount; `GET /api/admin/keys` and `sanitizeKeyRecord` strip any `api_key` or `key_hash` fields. |
| N3 | BFF proxy (`proxy.ts`) runs all 6 response kinds through explicit allowlist sanitizers (`sanitizeOverviewResult`, `sanitizeLogsPage`, `sanitizeRoutesResponse`, `sanitizeKeysListResponse`, `sanitizeKeyRecord`, `sanitizeCreateKeyResponse`), and UI drawers (`LogDetailDrawer`, `RoutesClient`) render allowlisted fields only, dropping unknown/sensitive fields before render. |
| N4 | Clicking "Revoke" on a key row only opens `RevokeKeyDialog`; `POST /api/admin/keys/{id}/revoke` is guarded by `verifySameOriginRequest` (blocking same-site cross-port/subdomain CSRF) and invoked solely from the dialog's explicit confirm handler, disabled while in flight, and hidden/disabled for already-revoked keys. |
| N5 | Upstream `401` in `proxyAdminRequest` and `POST /api/auth/logout` both expire `tg_admin_session` (`Max-Age=0`), all `/api/admin/*`, `/api/auth/*`, and protected page responses send `Cache-Control: no-store, private` (`force-dynamic`), and `apiFetch` triggers `AuthBoundary` to clear in-memory React state and execute `window.location.assign("/login")` so `bfcache` / Next router cache cannot show stale admin data. |

---

## Risks & Concerns

| Concern | Location (file:line) | Impact | Mitigation |
| --- | --- | --- | --- |
| Next.js Edge Middleware cannot import `node:crypto` | `app/frontend/src/middleware.ts` | Build fails if Node-only crypto is imported in middleware | Use Web Crypto API (`globalThis.crypto.subtle`) exclusively in `src/lib/session.ts` so the exact same module runs in Edge Middleware, Node Route Handlers, Server Components, and Vitest. |
| Ephemeral `SESSION_SECRET` mismatch across Next.js Edge/Node workers in dev | `app/frontend/src/lib/session.ts`, `src/app/(dashboard)/layout.tsx` | Cookie sealed in Node route handler could fail verification in Edge middleware if each runtime generated a different random secret | In non-production dev when `SESSION_SECRET` is unset, `middleware.ts` checks cookie presence while `src/app/(dashboard)/layout.tsx` (`force-dynamic`, Node runtime) and every Route Handler perform full `AES-256-GCM` decryption and redirect/reject invalid or expired tokens. In `NODE_ENV=production`, `SESSION_SECRET` (>= 32 bytes) is required and shared across both runtimes. |
| Raw `SESSION_SECRET` > 32 bytes throws `DataError` in `AES-GCM` `importKey` | `app/frontend/src/lib/session.ts` | Production fails at runtime with valid 43-char base64 or 64-char hex secret | Require `byteLength >= 32` in production and derive an exact 32-byte key via `SHA-256` in Web Crypto. |
| `Secure` cookie over local plain-HTTP `next start` | `app/frontend/src/lib/session.ts` | Browser or `curl` testing `http://localhost:3000` in production build could drop `Secure` cookies | Use `shouldUseSecureCookie(req)` checking HTTPS / `x-forwarded-proto` / `FORCE_SECURE_COOKIE` / non-localhost production host. |
| Same-site CSRF across localhost ports / sibling subdomains | `app/frontend/src/lib/proxy.ts` | `SameSite=Lax` alone permits same-site `POST` to `/api/admin/keys/{id}/revoke` | Enforce `verifySameOriginRequest` (`Origin` host check + `X-TokenGate-CSRF: 1` or `Content-Type: application/json`) on all state-changing `POST` handlers. |
| Floating-point precision loss converting USD budget to micro-USD | `app/frontend/src/lib/keys.ts` | e.g., `$19.99` becomes `19989999` micro-USD | Implement `parseUSDToMicroUSD` with pure string/integer arithmetic (max 6 decimal places). |
| Hydration mismatch on dark/light theme | `app/frontend/src/components/ThemeScript.tsx` | React console error on initial load | Apply `data-theme` in a synchronous inline `<script>` inside `<html>` with `suppressHydrationWarning` on `<html>`. |
| Non-existent/uninstalled React 19 incompatibilities with chart libraries | `app/frontend/src/components/Charts.tsx` | Peer dependency errors or SSR breakage | Use lightweight custom responsive SVG chart components with zero external charting dependency. |

---

## Tech Decisions (only non-obvious ones)

| Decision | Choice | Rationale |
| --- | --- | --- |
| Styling framework | Vanilla CSS Modules + CSS custom properties (`globals.css`) | Zero Tailwind version friction, full control over dark/light tokens, crisp operational aesthetics, follows `web-app-development` skill. |
| Session mechanism | Stateless `AES-256-GCM` sealed `HttpOnly` cookie via Web Crypto API (`SHA-256`-derived 32-byte key) | Avoids storing `ADMIN_API_KEY` client-side and requires no extra Redis/PostgreSQL tables in Next.js. |
| Visualization library | Custom responsive SVG components (`Charts.tsx`) | Zero peer-dep/SSR risk, minimal bundle size, crisp dark/light theming, full testability. |
| Icon library | `lucide-react` | Standard lightweight crisp stroke icons suitable for operational dashboards. |
| Test stack | Vitest + Testing Library (`jsdom`) | Fast execution, TypeScript-native, prints individual requirement-ID test names for `check_proofs.py`. |
| CI integration | Sibling `frontend` job in `.github/workflows/ci.yml` | Runs `npm ci`, `npm run lint`, `npm run typecheck`, `npm test`, and `npm run build` in `app/frontend` without altering the existing `go` job. |
