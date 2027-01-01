# TokenGate Frontend

Next.js (App Router, TypeScript) observability & management dashboard (**Spec 014**) and interactive public Mock Sandbox (**Spec 015**), styled with a vanilla CSS design system.

## Routes

- `/` — Overview dashboard (KPIs, budget utilization, timeseries, latency P95, provider/model/status breakdowns)
- `/logs` — Searchable, paginated, privacy-safe telemetry logs with metadata-only detail drawer
- `/keys` — Virtual API key management (create with one-time plaintext reveal, list, revoke)
- `/routes` — Fallback chains, sanitized upstream metadata, and live Redis circuit breaker states
- `/sandbox` — Interactive public Mock-Provider sandbox (latency/error injection, PII policies, fallback, SSE streaming)

## Local Development

```bash
cp .env.example .env.local
npm install
npm run dev
```

Make sure the Go gateway has this origin in `CORS_ALLOWED_ORIGINS` (e.g., `http://localhost:3000`) and `SANDBOX_ENABLED=true` to test `/sandbox`.

## Checks

```bash
npm test
npm run typecheck
npm run build
```
