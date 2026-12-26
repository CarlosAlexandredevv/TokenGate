# OpenAI-Compatible Provider Adapter Specification

**Approved**: 2026-12-26 - user: "sim"

## Problem Statement

TokenGate currently wires every target in `FALLBACK_CHAIN` to the in-memory `Mock` provider (`app/backend/cmd/gateway/main.go`). To finish Phase 1 and route real traffic to upstream LLMs (OpenAI, Groq, OpenRouter, Together, Ollama, vLLM), the gateway needs a stdlib-only OpenAI-compatible HTTP provider adapter configurable per fallback target, with strict secret isolation, safe error classification, bounded responses, and no redirect following.

## Goals

- [ ] Implement a concurrency-safe, stdlib-only OpenAI-compatible provider adapter calling `POST {base_url}/chat/completions` with Bearer auth, context timeout/cancellation, redirect blocking, and bounded response reading.
- [ ] Configure each target in `FALLBACK_CHAIN` via `FALLBACK_TARGET_<NAME>_TYPE` (`mock` default, or `openai`), `BASE_URL`, `API_KEY`, and optional `MODEL` override without leaking secrets or raw URLs in startup errors.
- [ ] Preserve non-retryable client `4xx` handling while mapping upstream `401`/`403` (server-side credential failures) to `502 upstream_auth_error` so fallback chains and the circuit breaker handle them safely.
- [ ] Keep Phase 1 scope lean: non-streaming `model` and `messages` only, zero new Go dependencies (consistent with `docs/adr/0001-go-stdlib-first.md`).

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Streaming SSE (`stream: true`) | Scheduled for Phase 2 (`README.md` roadmap). |
| Extra request parameters (`temperature`, `max_tokens`, `top_p`, `tools`, `response_format`) | Not part of the current `provider.ChatRequest` contract; deferred to keep this PR minimal. |
| Anthropic Messages API and Google Gemini native adapters | Separate follow-up specs; OpenAI-compatible HTTP covers multiple vendors first. |
| Automatic HTTP retries inside the adapter | Fallback chains and circuit breakers already own retry/failover policy. |
| Dynamic provider config stored in PostgreSQL | Deferred follow-up feature. |
| Live paid API calls in automated CI tests | CI tests use `net/http/httptest` local servers; no external credentials in CI. |
| Token pricing calculation and telemetry persistence | Phase 2 async telemetry pipeline. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Provider `API_KEY` or upstream `Authorization` header appears in HTTP responses, config validation errors, adapter errors, or logs | CFG-02, OAI-07, OBS-01 |
| N2 | Client-caused `4xx` errors (`400`–`499` excluding `429`, `401`, and `403`) trigger fallback or record circuit breaker failures | OAI-03 |
| N3 | Prompts, completion contents, or raw upstream error bodies are logged or echoed verbatim when unstructured | OAI-06, OAI-07, OBS-01 |
| N4 | HTTP `3xx` redirects from an upstream target are followed (which could forward `Authorization` to another host) | OAI-08 |
| N5 | An upstream response is read without a size limit or ignores context timeout/cancellation | OAI-09, OAI-10 |

## External behavior

| Behavior relied on | Verified by | Evidence |
| --- | --- | --- |
| `POST {base_url}/chat/completions` accepts JSON `{model, messages, stream: false}` with `Authorization: Bearer <key>` and returns OpenAI-compatible JSON containing `id`, `object`, `created`, `model`, `choices`, `usage` | doc | `https://platform.openai.com/docs/api-reference/chat/create` (checked 2026-12-26) |
| Upstream error responses follow `{"error": {"message", "type", "param", "code"}}` on `4xx`/`5xx`, though some proxies/gateways return non-JSON or omit `type`/`code` fields | doc | `https://platform.openai.com/docs/guides/error-codes` and `https://platform.openai.com/docs/api-reference/chat/create` (checked 2026-12-26) |
| Go `http.Client.CheckRedirect` returning `http.ErrUseLastResponse` stops redirect following and returns the `3xx` response directly | doc | `https://pkg.go.dev/net/http#Client` (checked 2026-12-26) |
| Go `io.LimitReader` caps upstream response body reads to protect gateway memory | doc | `https://pkg.go.dev/io#LimitReader` (checked 2026-12-26) |

## Assumptions & Open Questions

Only defaults not explicitly settled by user answers are listed below for confirmation when approving this spec.

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Default `BASE_URL` and URL normalization | Default `https://api.openai.com/v1`; trim trailing `/` before appending `/chat/completions`; accept `http://` and `https://` schemes (for local Ollama/vLLM and `httptest`); reject userinfo/query/fragment or invalid URLs without echoing the raw URL. | Matches OpenAI-compatible servers (including localhost) while preventing credential leaks in startup errors (`3c0e7d2`). | y - Q6 delegated |
| Upstream response body limit | Cap reads at `4 MiB` (`4 << 20` bytes); return a safe `502 server_error / invalid_upstream_response` if exceeded or truncated. | Large enough for normal completions while protecting gateway memory against runaway responses. | y - Q6 delegated |
| Error message sanitization for non-401/403 upstream errors | Parse `error.{type,code,message}` only when upstream returns valid JSON; truncate `message` to `256` bytes and drop it completely for `5xx`, `3xx`, or non-JSON bodies, returning generic safe messages. Never include raw body text. | Preserves actionable OpenAI `400` messages while preventing raw HTML/PII/secret dumps on `5xx` or malformed responses. | y - Q6 delegated |
| `X-Gateway-Model` when `MODEL` override is configured | Keep `X-Gateway-Model` as the client-requested `req.Model` and apply the target's `MODEL` override only inside the upstream request body (leaving `ChatResponse.Model` as returned by upstream). | Zero change to existing `handler/chat.go` tests and contract while letting operators inspect the exact upstream model in JSON `response.model`. | y - Q6 delegated |
| `FALLBACK_TARGET_<NAME>_TYPE` valid values | Case-insensitive `mock` (default when unset/blank) or `openai`. Reject any other value at startup. | Minimal surface matching existing `FALLBACK_TARGET_<NAME>_*` naming in `config.go`. | y - Q6 delegated |
| `http.Client` timeout & transport reuse | Reuse one `*http.Client` per adapter instance with `CheckRedirect` returning `http.ErrUseLastResponse` and default `http.Transport` clone (`Timeout: 0`, relying on per-attempt `context.WithTimeout` from `fallback.Executor`). | Connection pooling across requests with zero risk of a client timeout overriding `ATTEMPT_TIMEOUT`. | y - Q6 delegated |
| `3xx` redirect response mapping | Return `provider.Error` with `StatusCode: 502`, `Type: "server_error"`, `Code: "upstream_redirect"`, triggering fallback and circuit breaker failure. | Redirects indicate misconfiguration or hostile upstream; never follow with Bearer token. | y - Q6 delegated |

**Open questions:** none - all resolved or logged above.

## Answers

- Q1 (Adapter type): "ok" (accepted recommended: generic OpenAI-compatible HTTP adapter calling `POST {base_url}/chat/completions`, Go stdlib `net/http` only) - criteria OAI-01, OAI-02
- Q2 (Target configuration): "ok" (accepted recommended: per-target `FALLBACK_TARGET_<NAME>_TYPE` default `mock` or `openai`, `BASE_URL` default `https://api.openai.com/v1`, required `API_KEY` for `openai`, optional `MODEL` override) - criteria CFG-01, CFG-02, CFG-03, OAI-01
- Q3 (Upstream `401`/`403` handling): "ok" (accepted recommended: map upstream `401`/`403` to `502` `upstream_auth_error`, allow fallback and count toward circuit breaker) - criteria OAI-04
- Q4 (Payload scope): "ok" (accepted recommended: keep `model`, `messages`, non-streaming; SSE and extra params out of scope) - Out of Scope, criteria OAI-01
- Q5 (Must never N1–N5): "ok" (confirmed N1–N5) - criteria CFG-02, OAI-03, OAI-06, OAI-07, OAI-08, OAI-09, OAI-10, OBS-01
- Q6 (Spec approval & 7 defaults): "sim" - Assumptions, criteria OAI-01, OAI-06, OAI-08, OAI-09, OAI-11, CFG-01, CFG-02, CFG-03

## User Stories

### P1: OpenAI-Compatible HTTP Adapter ⭐ MVP

**User Story**: As a client application calling `POST /v1/chat/completions`, I want TokenGate to forward requests to a configured OpenAI-compatible upstream provider so that I receive real model completions behind TokenGate's auth, fallback chains, and circuit breaker.

**Why P1**: Completes the final Phase 1 roadmap item (`First real provider adapter`).

**Acceptance Criteria** (each line is one EARS pattern, and starts with its requirement ID):

1. **OAI-01** WHEN `ChatCompletion` is called on the OpenAI-compatible adapter THEN the system SHALL send `POST {base_url}/chat/completions` (with trailing `/` trimmed from `base_url`) with headers `Content-Type: application/json` and `Authorization: Bearer <api_key>`, and a JSON body containing `model` (the target's `MODEL` override if non-empty, otherwise `req.Model`), `messages`, and `stream: false`.
2. **OAI-02** WHEN the upstream responds with HTTP `200` and a valid JSON `ChatResponse` containing at least one choice THEN the system SHALL return the decoded `provider.ChatResponse` including `id`, `object`, `created`, `model`, `choices`, and `usage` (`prompt_tokens`, `completion_tokens`, `total_tokens`).
3. **OAI-03** IF the upstream responds with a client HTTP status in `400`–`499` other than `401`, `403`, or `429` THEN the system SHALL return a `*provider.Error` preserving that exact `StatusCode` (so `fallback.Executor` does NOT trigger fallback and does NOT record a circuit breaker failure).
4. **OAI-04** IF the upstream responds with HTTP `401` or `403` THEN the system SHALL return a `*provider.Error` with `StatusCode: 502`, `Type: "server_error"`, `Code: "upstream_auth_error"`, and a generic message without the API key or raw body (so `fallback.Executor` triggers fallback and records a circuit breaker failure).
5. **OAI-05** IF the upstream responds with HTTP `429` THEN the system SHALL return a `*provider.Error` with `StatusCode: 429`, `Type: "rate_limit_error"`, and `Code: "rate_limit_exceeded"` (or upstream `code` if present and non-empty), allowing fallback and circuit breaker recording.
6. **OAI-06** IF the upstream responds with HTTP `500`–`599` THEN the system SHALL return a `*provider.Error` with that `StatusCode`, `Type: "server_error"`, `Code: "upstream_error"`, and a generic message that omits the raw upstream response body.
7. **OAI-07** IF any error is returned by the adapter (config, network, HTTP error, decode error) THEN the system SHALL NOT include the provider `api_key` or the `Authorization` header value anywhere in the error string or `*provider.Error.Message`.
8. **OAI-08** IF the upstream responds with an HTTP `3xx` redirect status THEN the system SHALL NOT follow the redirect and SHALL return a `*provider.Error` with `StatusCode: 502`, `Type: "server_error"`, `Code: "upstream_redirect"`.
9. **OAI-09** IF the upstream response body exceeds `4 MiB`, fails to decode as JSON, or has zero `choices` on HTTP `200` THEN the system SHALL return a `*provider.Error` with `StatusCode: 502`, `Type: "server_error"`, `Code: "invalid_upstream_response"` without echoing the raw body.
10. **OAI-10** IF the request `ctx` is canceled or its deadline expires before or during the upstream HTTP call THEN the system SHALL abort the call and return an error wrapping `ctx.Err()` (`context.Canceled` or `context.DeadlineExceeded`).
11. **OAI-11** The adapter SHALL sanitize JSON error `message` fields returned on non-`401`/non-`403` `4xx` responses by truncating to `256` bytes and falling back to a generic status message when the body is non-JSON or `error.message` is blank.

**Independent Test**: Run `go test -race -v ./internal/provider` against `httptest.NewServer` verifying request method/path/headers/body, `MODEL` override, `200` decoding, `400`/`404`/`422` non-retryable propagation, `401`/`403` mapping to `502`, `429` mapping, `5xx` body redaction, `3xx` redirect blocking, `>4 MiB` cap, invalid/empty `choices`, context cancel/deadline, and zero API key leakage.

---

### P1: Per-Target Provider Configuration & Gateway Wiring ⭐ MVP

**User Story**: As a platform operator, I want to configure real OpenAI-compatible targets alongside mock targets in `FALLBACK_CHAIN` via environment variables so that I can run mixed chains (e.g., `openai-primary,mock-fallback`) with no code changes.

**Why P1**: Wires the adapter into the running gateway executable and enables end-to-end failover tests.

**Acceptance Criteria** (each line is one EARS pattern, and starts with its requirement ID):

1. **CFG-01** WHEN `FALLBACK_TARGET_<NAME>_TYPE` is unset or blank THEN the system SHALL default target `<NAME>` to `"mock"`; WHEN set (case-insensitive) to `"mock"` or `"openai"` THEN the system SHALL parse its target configuration; IF set to any other value THEN the system SHALL fail startup with an error naming the env var.
2. **CFG-02** WHERE target `<NAME>` has `TYPE=openai`, IF `FALLBACK_TARGET_<NAME>_API_KEY` is missing or whitespace-only THEN the system SHALL fail startup with an error naming the env var (never echoing the secret); IF `FALLBACK_TARGET_<NAME>_BASE_URL` is set to a URL without `http://` or `https://` scheme, with empty host, or containing userinfo/query/fragment THEN the system SHALL fail startup without echoing the raw URL.
3. **CFG-03** WHERE target `<NAME>` has `TYPE=openai`, WHEN `FALLBACK_TARGET_<NAME>_BASE_URL` is unset or blank THEN the system SHALL default it to `"https://api.openai.com/v1"`, and WHEN `FALLBACK_TARGET_<NAME>_MODEL` is non-empty THEN the system SHALL store its trimmed value as the target's model override.
4. **WIRE-01** WHEN the gateway builds the provider chain in `cmd/gateway/main.go` THEN the system SHALL construct an OpenAI-compatible adapter for each target with `TYPE=openai` and a `Mock` provider for each target with `TYPE=mock`, preserving `FALLBACK_CHAIN` order.
5. **OBS-01** The gateway SHALL NOT log provider `API_KEY`, upstream `Authorization` headers, prompt/completion content, or raw upstream response bodies during startup or request handling.

**Independent Test**: Run `go test -race -v ./internal/config` for default/valid/invalid target types, missing `API_KEY`, malformed `BASE_URL` redaction, and `MODEL` override; verify `cmd/gateway` builds and passes a mixed-chain fallback integration test (`openai` returning `401` or `500` falling back to `mock`).

---

## Run & Build

**Run provider**: `cd app/backend && go test -v ./internal/provider`
**Run config**: `cd app/backend && go test -v ./internal/config`
**Run gateway**: `cd app/backend && go test -v ./cmd/gateway`
**Run fallback**: `cd app/backend && go test -v ./internal/fallback`
**Run handler**: `cd app/backend && go test -v ./internal/handler`
**Build**: `cd app/backend && go build ./...`

## Sources

- `README.md` - Phase 1 roadmap (`First real provider adapter`)
- `docs/adr/0001-go-stdlib-first.md` - stdlib-first Go dependency constraint
- `app/backend/internal/provider/provider.go` - existing `Provider` interface and `Error` type
- `app/backend/internal/fallback/executor.go` - existing `4xx` vs `429`/`5xx` classification and per-attempt timeout
- `app/backend/internal/config/config.go` - existing `FALLBACK_TARGET_<NAME>_*` convention
