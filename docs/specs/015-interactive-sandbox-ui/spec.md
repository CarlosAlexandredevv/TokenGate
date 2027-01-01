# Interactive Public Sandbox UI Specification

**Status:** Implemented

## Problem Statement

TokenGate's backend exposes `POST /sandbox/chat/completions` (Spec 013) to demonstrate latency/error injection, isolated circuit breaker + fallback transitions, real PII guardrails (`off`, `block`, `redact`), and SSE streaming safely against Mock Providers. Evaluators need an interactive browser UI under `/sandbox` to exercise these capabilities visually and inspect every `X-Gateway-*` and `X-RateLimit-*` response header in real time.

## Goals

- Provide a dedicated `/sandbox` route inside `app/frontend/` integrated with the shared navigation shell.
- Support both non-streaming JSON and SSE streaming (`text/event-stream` ending with `data: [DONE]`) with live token output and TTFT measurement.
- Expose all Spec 013 controls: `latency_ms` slider (capped at `2000ms`), `inject_error` (`0` | `429` | `500`), `enable_fallback` toggle, `pii_policy` (`off` | `block` | `redact`), `stream` toggle, and `reset_breaker` button.
- Visualize the execution path (Client → PII Guardrail → Primary Mock Breaker → Fallback Mock) and display every returned gateway header clearly.

## Out of Scope

| Feature | Reason |
| --- | --- |
| Calling real paid LLM providers from Sandbox | Non-negotiable isolation rule from Spec 013 (`N2`). |
| Requiring `ADMIN_API_KEY` on `/sandbox` | Sandbox is a public showcase endpoint. |
| Persisting user prompts containing test PII to backend or `localStorage` | Prompts remain in transient browser component state only. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Send `ADMIN_API_KEY` on `POST /sandbox/chat/completions` requests | SBOX-01 |
| N2 | Persist sandbox prompt text to `localStorage` or `sessionStorage` | SBOX-01 |
| N3 | Hang or crash on malformed SSE frames or abrupt stream disconnection | SBOX-03 |

---

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| `/sandbox` request composer | build + test | Sends `POST /sandbox/chat/completions` with `{ model, messages, stream, sandbox: { latency_ms, inject_error, enable_fallback, pii_policy, reset_breaker } }` without `ADMIN_API_KEY` |
| SSE stream parser | unit test | Parses `data: {...}` chunks, accumulates `choices[0].delta.content`, detects `data: [DONE]`, handles split chunks and error events gracefully |
| Response & Header Inspector | build + test | Displays `X-Request-Id`, `X-Gateway-Mode`, `X-Gateway-Provider`, `X-Gateway-Fallback-Count`, `X-Gateway-Skipped-Open`, `X-Gateway-Circuit-State`, `X-Gateway-PII-Action`, `X-Gateway-PII-Count`, `X-RateLimit-*`, `Retry-After`, total latency, and TTFT |
| Disabled / Rate-Limited states | build + test | Renders clear guidance for `404 sandbox_disabled`, `422 pii_detected`, `429` rate limits (with `Retry-After`), and `503 circuit_open` |

---

## Assumptions & Open Questions

| Assumption | Chosen default | Rationale | Confirmed |
| --- | --- | --- | --- |
| Synthetic sample prompts | Include one-click sample chips (clean prompt, synthetic CPF/email PII prompt, stress test prompt) | Lets visitors test `block` and `redact` modes immediately without typing | y |
| Default model | `gpt-4o-mini` | Compatible with built-in Mock Provider default configuration | y |

Open questions: none.

## Answers

- **User request**: "Pode seguir com spec da 14 e 15 e começar a implementar logo em seguida" -> Scope approved for immediate specification and implementation alongside Spec 014.

---

## Acceptance Criteria

- **SBOX-01** When the user submits a request on `/sandbox`, the UI SHALL call `POST {gatewayUrl}/sandbox/chat/completions` without an `Authorization` header, passing `model`, `messages`, `stream`, and `sandbox` controls (`latency_ms` 0–2000, `inject_error` 0|429|500, `enable_fallback`, `pii_policy` off|block|redact, optional `reset_breaker`).
- **SBOX-02** When the user clicks quick prompt presets (Normal, PII Sample with synthetic CPF/email, Fallback Demo), the UI SHALL populate the prompt composer and optional recommended controls without auto-submitting.
- **SBOX-03** When `stream: true` is enabled, the UI SHALL consume the `text/event-stream` response incrementally, measure Time-to-First-Token (`TTFT`), append streamed `delta.content`, handle `data: [DONE]`, and surface mid-stream `event: error` payloads or malformed chunks safely without crashing.
- **SBOX-04** When the gateway responds (success or error), the UI SHALL display the returned `X-Request-Id`, `X-Gateway-Mode`, `X-Gateway-Provider`, `X-Gateway-Fallback-Count`, `X-Gateway-Skipped-Open`, `X-Gateway-Circuit-State`, `X-Gateway-PII-Action`, `X-Gateway-PII-Count`, and `X-RateLimit-*` headers alongside a live execution pipeline visualization.
- **SBOX-05** When `POST /sandbox/chat/completions` returns `404` (`sandbox_disabled`), `422` (`pii_detected`), `429` (rate limit with `Retry-After`), `502`/`503` (upstream fault / `circuit_open`), or a network error, the UI SHALL render a clear contextual status card explaining the exact gateway behavior.
