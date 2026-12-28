# Streaming SSE with Accurate Token Accounting Specification

**Approved**: 2026-12-28 - user: "Fase 2 — Spec 009"

## Problem Statement

TokenGate currently rejects `POST /v1/chat/completions` requests with `"stream": true` (`400 invalid_request`). Real LLM clients rely on Server-Sent Events (SSE) for low time-to-first-token (TTFT) UX, while multi-tenant governance still requires pre-flight PII inspection, RPM/TPM rate limiting, atomic monthly USD budget enforcement, circuit-breaker resilience, and accurate post-stream token and cost accounting — including when upstreams omit usage chunks, fail mid-stream, or clients disconnect early.

## Goals

- [ ] Support `POST /v1/chat/completions` with `"stream": true` (and optional `stream_options.include_usage`) over SSE (`text/event-stream`), flushing every chunk immediately and terminating clean streams with `data: [DONE]\n\n`.
- [ ] Implement streaming in both the built-in Mock provider (deterministic chunks, configurable pre-stream/mid-stream errors, optional usage omission) and the OpenAI-compatible HTTP adapter (always requesting `stream_options: { include_usage: true }` upstream, parsing SSE lines, sanitizing errors).
- [ ] Preserve full pre-flight governance (auth, model scoping, PII guardrail `off`/`block`/`redact`, RPM/TPM reservation, atomic monthly budget reservation) and pre-first-chunk fallback/circuit-breaker resilience before committing HTTP `200` SSE headers.
- [ ] Perform accurate post-stream TPM and monthly budget reconciliation across all stream outcomes (clean completion with upstream usage, clean completion without upstream usage via deterministic fallback estimation, mid-stream upstream error, and client cancellation) without leaking reservations or tripping the circuit breaker on client disconnects.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Output/response-side PII scanning or redaction over streamed deltas | Consistent with Spec 008: only pre-flight request PII inspection is in scope. |
| Mid-stream fallback to a secondary provider after HTTP `200` headers or chunks are sent | HTTP headers and partial tokens are already committed to the client; transparent retry is impossible without corrupting the stream. |
| Persisting per-request streaming telemetry events to PostgreSQL / Redis Streams | Deferred to the async telemetry pipeline spec (next Phase 2 item). |
| Per-token BPE / tiktoken tokenizer dependency | Keeps zero external tokenizer dependencies (ADR-0001); deterministic `ceil(len/4)` fallback is used only when upstream omits usage or disconnects early. |
| Function calling / tool_calls delta schema extensions | Only standard chat `delta.role` / `delta.content` and `finish_reason` / `usage` are in scope. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Commit HTTP `200 text/event-stream` headers or emit any SSE bytes before the first valid upstream chunk is received, preventing transparent pre-first-chunk fallback or JSON error envelopes | SSE-05, SSE-06 |
| N2 | Trip the circuit breaker or record an upstream failure when the client cancels/disconnects (`context.Canceled`) before or during streaming | SSE-08 |
| N3 | Leak a pre-flight TPM or monthly budget reservation on pre-first-chunk failure, mid-stream upstream error, or client disconnect | SSE-06, SSE-07, SSE-08, SSE-10 |
| N4 | Log raw prompts, streamed completion deltas, raw PII values, or provider API keys in structured logs or SSE error events | SSE-09, SSE-12 |
| N5 | Trigger provider fallback on non-retryable upstream client `4xx` errors (`400`, `404`, `422`, etc., excluding `429`) | SSE-05 |

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| OpenAI-compatible `POST /chat/completions` (`stream: true`) | doc | Accepts `"stream": true` and `"stream_options": {"include_usage": true}` with `Accept: text/event-stream`; responds `200 text/event-stream` with `data: <JSON>\n\n` chunks, optional keep-alive `: ...` comments, final usage chunk, and `data: [DONE]\n\n` |
| Upstream non-200 error before stream start | test | Returns JSON error envelope; mapped identically to Spec 005 (`401`/`403` -> `502 upstream_auth_error`, `429` -> `429`, `4xx` -> sanitized client `4xx`, `5xx` -> `5xx`, `3xx` -> `502 upstream_redirect`) |

## Assumptions & Open Questions

- `stream_options` is only valid when `stream: true`; sending `stream_options` with `stream: false` returns `400 invalid_request`.
- When the downstream client does NOT set `stream_options.include_usage: true`, TokenGate still requests usage from the upstream provider for internal accounting, strips usage-only chunks (`choices: []`, `usage != nil`) from the client SSE stream, and strips `usage` from forwarded choice chunks so the wire format matches OpenAI's contract. When `stream_options.include_usage: true` is set by the client, the usage chunk is forwarded verbatim before `data: [DONE]\n\n`.
- `AttemptTimeout` in `fallback.Executor` bounds upstream connection + time-to-first-chunk (TTFT), not total stream duration, so long-running legitimate streams are not aborted mid-response. Once the first chunk arrives, the handler clears the per-response write deadline via `http.ResponseController.SetWriteDeadline(time.Time{})` so `http.Server.WriteTimeout` does not terminate active SSE streams.
- On mid-stream upstream error after HTTP `200` headers are committed, the gateway emits a terminal `event: error\ndata: {"error":{"message":"...","type":"server_error","code":"stream_error"}}\n\n` frame, records a circuit breaker failure, and reconciles TPM + monthly budget against the prompt + partial completion tokens already delivered.
- On client cancellation mid-stream, the gateway stops reading from upstream promptly, releases any half-open circuit breaker probe without recording a failure, and reconciles TPM + monthly budget against the prompt + partial completion tokens already delivered using `context.WithoutCancel`.
- Fallback token estimation (when upstream omits usage or stream terminates before the usage chunk) uses `ratelimit.EstimatePromptTokens(req.Messages)` (post-PII redaction) for prompt tokens and `ceil(len(strings.TrimSpace(accumulatedContent)) / 4)` (0 when empty) for completion tokens.
- Open questions: none.

## Answers

- **Q1 (Usage chunk forwarding)**: "Always request stream_options.include_usage upstream for accurate internal token accounting, and forward usage chunks to the client only when the client requests stream_options.include_usage: true." -> SSE-03, SSE-04
- **Q2 (Pre-first-chunk vs mid-stream failure)**: "Await the first valid chunk before committing HTTP 200 SSE headers so pre-first-chunk errors fall back cleanly or return a JSON error envelope; mid-stream errors emit a terminal SSE error event, record a breaker failure, and reconcile partial tokens/cost." -> SSE-05, SSE-06, SSE-07
- **Q3 (Client disconnect accounting)**: "Stop upstream reads promptly, do not trip the circuit breaker, and reconcile partial tokens/cost via context.WithoutCancel." -> SSE-08, SSE-10

## User Stories

### US-1: Streaming Chat Completions over SSE
As an API consumer, I want to send `POST /v1/chat/completions` with `"stream": true` so that I receive incremental token deltas over SSE with low TTFT and full OpenAI wire compatibility.

### US-2: Resilient Pre-First-Chunk Fallback & Clean Mid-Stream Termination
As a platform operator, I want pre-first-chunk upstream failures to transparently fall back across the provider chain without corrupting client streams, while mid-stream failures and client disconnects update circuit breakers accurately without false outages.

### US-3: Accurate Streaming Governance & Cost Accounting
As a multi-tenant administrator, I want PII guardrails, RPM/TPM rate limits, and atomic monthly USD budgets to enforce and reconcile streaming requests accurately using upstream usage chunks (or deterministic fallback estimates when omitted or interrupted).

---

## Acceptance Criteria

### Happy-Path SSE & Wire Format

- **SSE-01** `POST /v1/chat/completions` with `"stream": true` returns HTTP `200` with headers `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `Connection: keep-alive`, `X-Accel-Buffering: no`, `X-Request-Id`, `X-Gateway-Provider`, `X-Gateway-Model`, `X-Gateway-Fallback-Count`, and streams `data: <chat.completion.chunk JSON>\n\n` frames flushed per chunk followed by `data: [DONE]\n\n`.
- **SSE-02** Request validation accepts `stream: true` with optional `stream_options: { include_usage: true|false }` and rejects `stream_options` when `stream: false` with HTTP `400 invalid_request`.
- **SSE-03** When `stream_options.include_usage` is `true`, the final upstream usage chunk is forwarded to the client before `data: [DONE]\n\n`. When omitted or `false`, usage-only chunks are stripped from the client wire stream while still used internally for token and cost reconciliation.

### OpenAI-Compatible Adapter & Mock Provider

- **SSE-04** `OpenAICompatible.ChatCompletionStream` sends `stream: true` and `stream_options: { include_usage: true }`, ignores SSE comment lines (`: ...`), handles `data:` with or without a space, stops on `data: [DONE]`, rejects non-`text/event-stream` `200` responses as `502 invalid_upstream_response`, rejects malformed SSE JSON as `502`, and never leaks the provider API key in errors.

### Fallback, Circuit Breaker & Edge Cases

- **SSE-05** Pre-first-chunk upstream failures (connection error, `5xx`, `429`, `401`/`403` mapped to `502`, TTFT `AttemptTimeout`, or empty stream closing before any chunk) record a circuit breaker failure and transparently fall back to the next provider before committing HTTP `200` headers; non-retryable client `4xx` errors return the JSON error envelope immediately without fallback or breaker failure.
- **SSE-06** When all providers fail before the first chunk (or all circuits are OPEN), the handler returns a standard JSON error envelope (`502`/`503`/`504`/`4xx`), refunds reserved TPM tokens and monthly budget, and emits zero SSE frames.
- **SSE-07** Mid-stream upstream failures (after HTTP `200` and at least one chunk have been sent) do NOT trigger fallback, emit a terminal `event: error\ndata: {"error":...}\n\n` frame, record a circuit breaker failure, and reconcile TPM and monthly budget against partial tokens consumed.
- **SSE-08** Client cancellation (`context.Canceled`) before or during streaming stops upstream reads promptly, releases any half-open probe without recording a circuit breaker failure, and reconciles TPM (refunding full reservation if pre-first-chunk; reconciling partial tokens if mid-stream) and monthly budget cleanly using `context.WithoutCancel`.

### Governance & Accurate Token/Cost Accounting

- **SSE-09** Pre-flight PII guardrail (`off`, `block` -> `422 pii_detected` JSON before upstream/rate-limit/budget, `redact` -> redacted messages forwarded to upstream and token estimation) applies identically to `stream: true` requests, with `X-Gateway-PII-Action` and `X-Gateway-PII-Count` headers and zero raw PII in logs.
- **SSE-10** RPM/TPM rate limiting and atomic monthly USD budget enforce pre-flight reservations identically for `stream: true` (`429`, `402`, `503` fail-closed JSON envelopes) and reconcile post-stream using exact upstream `usage` when present or deterministic fallback estimation (`usage_source="estimated"`) when upstream omits usage or terminates early.
- **SSE-11** Concurrent streaming requests under `go test -race` complete without data races, goroutine leaks, or corrupted SSE frames, and reconcile Redis TPM and budget counters accurately.
- **SSE-12** Structured completion logs for streaming requests include `stream=true`, `ttft_ms`, `latency_ms`, `prompt_tokens`, `completion_tokens`, `usage_source` (`"upstream"` or `"estimated"`), `provider`, `model`, `fallback_count`, `skipped_open_count`, and PII metadata, while never logging raw prompts, streamed content, raw PII, or provider secrets.
