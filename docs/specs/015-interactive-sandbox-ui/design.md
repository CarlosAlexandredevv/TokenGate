# Interactive Public Sandbox UI Design

## Architecture Overview

Spec 015 adds the `/sandbox` route and SSE streaming parser inside `app/frontend/`:

- `src/lib/sse.ts`: Pure, unit-tested streaming SSE chunk parser (`parseSSEBuffer`) that handles arbitrary network chunk boundaries, `data: [DONE]`, JSON `delta.content`, and error payloads without crashing.
- `src/lib/api.ts`: Adds `sendSandboxRequest(...)` targeting `POST /sandbox/chat/completions` (strictly omitting `Authorization`).
- `src/app/sandbox/page.tsx`: Two-column responsive workbench:
  - **Left column (Controls & Composer):** Preset chips, prompt textarea, model selector, `latency_ms` range slider (`0..2000ms`), `inject_error` segmented selector (`None`, `429`, `500`), `pii_policy` segmented selector (`off`, `block`, `redact`), `enable_fallback` and `stream` switches, primary `Send Request` button, and `Reset Circuit Breaker` button.
  - **Right column (Pipeline Visualizer, Output & Headers):** Interactive 4-stage execution path (`Client` → `PII Guardrail` → `sandbox-primary` → `sandbox-fallback`), live streamed/JSON response panel with latency & TTFT metrics, raw response/error envelope tab, and structured `X-Gateway-*` / `X-RateLimit-*` header table.

## Security Mechanisms

| Spec Must Never | Mechanism |
| --- | --- |
| N1 (no `ADMIN_API_KEY` sent) | `sendSandboxRequest` constructs headers containing only `Content-Type: application/json`. |
| N2 (no prompt persistence) | Prompt text lives strictly in React `useState` inside `/sandbox/page.tsx`. |
| N3 (resilient SSE parsing) | `parseSSEBuffer` wraps `JSON.parse` in `try/catch` and preserves incomplete trailing lines across chunk boundaries. |
