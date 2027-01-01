# Observability & Management Dashboard Design

## Architecture Overview

`app/frontend/` is a Next.js App Router (TypeScript) application using vanilla CSS custom properties and zero heavy UI/chart dependencies:

- `src/app/layout.tsx` & `src/app/globals.css`: Dark developer observability design system with Inter + JetBrains Mono fonts, slate surface hierarchy, tabular numerals, semantic status tokens (emerald healthy, amber degraded/fallback, rose error/open).
- `src/lib/types.ts`: Strict TypeScript interfaces mirroring `app/backend/internal/analytics/types.ts`, `apikey.Record`, `handler.adminRoutesResponse`, and `sandbox.go`.
- `src/lib/format.ts`: Pure formatting utilities (`formatUSD`, `formatMicroUSD`, `formatCompactNumber`, `formatLatency`, `formatPct`, `formatRelativeTime`, `usdToMicroUSD`, `buildLogsQueryString`).
- `src/lib/api.ts`: Typed `fetch` client for all `/admin/*` endpoints with `Authorization: Bearer <key>`, structured error parsing (`GatewayApiError`), and timeout handling.
- `src/lib/demo-data.ts`: Deterministic sample fixtures used only when the user explicitly activates Demo Preview.
- `src/lib/session.tsx`: React Context holding `gatewayUrl`, `adminApiKey` (never persisted to `localStorage`; optional `sessionStorage`), `demoMode`, and connection drawer toggle.
- `src/components/`:
  - `AppShell.tsx`: Persistent left sidebar navigation, mobile drawer, top bar with active mode indicator, and Settings modal.
  - `Charts.tsx`: Crisp, responsive SVG charts (`TimeseriesChart`, `LatencyChart`, `BreakdownBarList`).
  - `StatusBadge.tsx`: Status code, PII action, key status, and circuit breaker state badges.
  - `LogDetailDrawer.tsx`: Slide-over drawer for privacy-safe `LogEntry` inspection.
  - `CreateKeyModal.tsx` & `RevealKeyModal.tsx`: Form validation + one-time plaintext API key display.
- Pages:
  - `src/app/page.tsx` — Overview Dashboard (`/`)
  - `src/app/logs/page.tsx` — Searchable Logs Explorer (`/logs`)
  - `src/app/keys/page.tsx` — Virtual API Keys Management (`/keys`)
  - `src/app/routes/page.tsx` — Routes & Circuit Breakers (`/routes`)

## Security Mechanisms

| Spec Must Never | Mechanism |
| --- | --- |
| N1 (no hardcoded/logged keys) | No default `ADMIN_API_KEY` in source or `.env.example`; `api.ts` never logs headers or tokens. |
| N2 (no plaintext virtual key storage) | `RevealKeyModal` stores plaintext only in transient component state and resets to `null` on close/unmount. |
| N3 (no raw prompts/PII in logs UI) | `LogEntry` type excludes prompts/completions/PII; drawer renders only typed metadata fields. |
| N4 (no silent demo fallback) | `api.ts` throws `GatewayApiError`; UI shows explicit error card unless `demoMode` is explicitly turned on. |
