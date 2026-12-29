# k6 Load Benchmark Suite & Concurrency/PII Integration Tests Specification

**Status:** Implemented

## Problem Statement

TokenGate's Phase 2 governance and telemetry capabilities (rate limiting, atomic monthly USD budget enforcement, distributed circuit breaker, pre-flight PII guardrail, SSE streaming, async telemetry, and OpenTelemetry instrumentation) are implemented individually, but Phase 2 cannot close without:

1. High-contention end-to-end concurrency integration tests running under `go test -race` that prove atomic budget invariants (zero overspend), RPM/TPM admission bounds, distributed circuit breaker transitions, and zero PII leakage across concurrent non-streaming and SSE flows.
2. A reproducible `k6` load benchmark suite targeting the README performance goal (`< 30 ms` P95 gateway overhead and `0%` error rate against the Mock Provider), backed by real measured numbers and transparent execution conditions.

## Goals

- Prove under `go test -race -count=1 ./...` that high-contention concurrent requests never overspend a key's monthly microdollar budget, strictly enforce RPM/TPM rate limits, safely transition the Redis-backed circuit breaker (`CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED` and `HALF-OPEN` -> `OPEN`), and never leak raw PII (CPF, CNPJ, email, Brazilian phone, credit card) in non-streaming or SSE flows.
- Provide reproducible `k6` load test scripts under `benchmarks/k6/` for both non-streaming (`baseline-chat.js`) and SSE streaming (`streaming-sse.js`) workloads, plus a self-contained local benchmark server (`cmd/benchserver`) that runs the real TokenGate HTTP stack with `miniredis/v2` and the Mock Provider when Docker is unavailable.
- Measure real `k6` and Go benchmark numbers (never fabricated) and record them with exact execution conditions in `README.md` and `proofs.md`, completing Phase 2 on the roadmap.

## Out of Scope

| Feature | Reason |
| --- | --- |
| Distributed multi-node `k6` clusters or cloud load generators | Phase 2 targets reproducible single-host gateway overhead benchmarks against the Mock Provider. |
| Benchmarking real external LLM APIs (OpenAI, Anthropic, Gemini) | External network and model inference latency would obscure TokenGate's own gateway overhead. |
| Adding `k6` execution as a mandatory GitHub Actions CI job | CI remains focused on fast Go format, vet, race tests, and build checks. |
| Phase 3 Next.js dashboard or public sandbox deployment | Covered in Phase 3 after Phase 2 completion. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Fabricate, extrapolate, or hand-edit benchmark numbers in `README.md`, `proofs.md`, or PR descriptions; every reported figure must come directly from an executed command | BENCH-06 |
| N2 | Allow raw PII values (CPF, CNPJ, email, phone, credit card) or virtual API key secrets to leak into HTTP responses, error envelopes, structured `slog` logs, `telemetry.Event` payloads, or OpenTelemetry spans/metrics | BENCH-04 |
| N3 | Exceed a key's monthly microdollar budget (`spent_micro_usd > limit_micro_usd`) or exhibit data races under high-contention concurrent requests | BENCH-01, BENCH-02, BENCH-03 |
| N4 | Commit temporary binaries (`k6`, compiled servers) or `.env` secrets to the repository | BENCH-05 |

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| `POST /v1/chat/completions` concurrency integration tests (`go test -race`) | test | Proves zero budget overspend under 64 concurrent requests, exact RPM/TPM admission & `429` headers, deterministic circuit breaker state transitions with fallback routing, and zero PII leakage across `off`/`block`/`redact` in sync & SSE modes |
| `app/backend/cmd/benchserver` local HTTP server | test | Serves `GET /healthz` and `POST /v1/chat/completions` wired through the full `handler.NewMux` governance pipeline backed by in-process `miniredis/v2` and the Mock Provider, with graceful shutdown |
| `benchmarks/k6/baseline-chat.js` & `streaming-sse.js` | test | Drives configurable VU/duration load against `BASE_URL` (default `http://127.0.0.1:18080`), validates JSON and SSE (`text/event-stream` + `data: [DONE]`) responses, and enforces `p(95) < 30ms` and `http_req_failed == 0` thresholds |
| `README.md` Benchmarks & Roadmap | doc | Publishes exact real measured `k6` and Go benchmark figures with transparent execution conditions and marks Phase 2 complete |

## Assumptions & Open Questions

- Local benchmark execution on machines without Docker uses `cmd/benchserver` (real TokenGate Go HTTP stack + in-process `miniredis/v2` + Mock Provider); this condition is explicitly disclosed alongside reported metrics so readers can distinguish loopback `miniredis` runs from Docker Redis/PostgreSQL runs.
- Existing `internal/handler` test helpers (`newMemoryKeyStore`, `newStubUsageStore`, `stubPricingStore`, `newTestObservability`, `recordingEmitter`) live in package `handler`, making `internal/handler/concurrency_pii_test.go` and `internal/handler/benchmark_test.go` the idiomatic home for full-pipeline HTTP integration tests and microbenchmarks.
- Open questions: none.

## Answers

- **Q1 (Benchmark harness without Docker)**: "Provide a minimal `cmd/benchserver` using the already-present `miniredis/v2` dependency and Mock Provider so `k6` can execute real HTTP load tests against the real `handler.NewMux` stack with zero Docker dependency, while `benchmarks/k6/` scripts also work unchanged against a live Docker Compose `cmd/gateway`." -> BENCH-05, BENCH-06
- **Q2 (PII leak verification scope)**: "Verify zero leakage of CPF, CNPJ, email, Brazilian phone, and Luhn-valid credit card numbers across HTTP responses, error envelopes, `slog` JSON logs, async `telemetry.Event` records, and OpenTelemetry spans/metrics under concurrent non-streaming and SSE traffic." -> BENCH-04
- **Q3 (No fabricated metrics)**: "Execute real `k6` runs and Go microbenchmarks, then record exact observed P50/P95/P99, RPS, error rate, and hardware/runtime conditions in `README.md` and `proofs.md`." -> BENCH-06

## User Stories

### US-1: High-Contention Governance & Resilience Confidence
As a platform engineer, I want race-tested concurrency integration tests for atomic monthly budgets, RPM/TPM rate limiting, and distributed circuit breaker transitions so that I can trust TokenGate under simultaneous multi-client load.

### US-2: End-to-End PII Zero-Leakage Guarantee
As a security-conscious developer, I want concurrent non-streaming and SSE tests verifying `off`, `block`, and `redact` PII policies across all five entity types so that raw PII never leaks into upstream prompts, responses, logs, telemetry, or OpenTelemetry exports.

### US-3: Reproducible k6 Load Benchmarks
As an evaluator or contributor, I want ready-to-run `k6` scripts and real documented benchmark results so that I can verify TokenGate meets its `< 30 ms` P95 gateway overhead target.

---

## Acceptance Criteria

### Concurrency & PII Integration Tests

- **BENCH-01** Launching 64 synchronized concurrent `POST /v1/chat/completions` requests against a tight monthly microdollar budget via `miniredis/v2` and the real Lua budget script admits the exact budgeted count (`200 OK`), rejects the remainder with `402 Payment Required` (`budget_exceeded`), reconciles usage with `spent_micro_usd <= limit_micro_usd` (zero overspend), and passes `go test -race`.
- **BENCH-02** Launching synchronized concurrent `POST /v1/chat/completions` requests against tight RPM and TPM limits via `miniredis/v2` and the real Lua rate-limit script enforces exact admission bounds, returns `429 Too Many Requests` (`rate_limit_exceeded`) with `Retry-After` and `X-RateLimit-*` headers on rejections, and passes `go test -race`.
- **BENCH-03** Driving concurrent requests through a primary/secondary fallback chain backed by `breaker.NewRedisBreaker` exercises `CLOSED` -> `OPEN` -> `HALF-OPEN` -> `OPEN` (failed probe) -> `HALF-OPEN` -> `CLOSED` (healthy probe) with deterministic fallback routing (`X-Gateway-Provider`, `X-Gateway-Fallback-Count`), zero unexpected `5xx` responses to callers, and zero data races.
- **BENCH-04** Running concurrent non-streaming (`stream: false`) and SSE streaming (`stream: true`) requests containing CPF, CNPJ, email, Brazilian phone, and credit card PII under `off`, `block`, and `redact` policies enforces expected status codes (`422` for `block`, `200` for `redact`/`off`), redacts all 5 entity types before reaching upstream in `redact` mode, emits `X-Gateway-PII-Action` and `X-Gateway-PII-Count`, and leaks zero raw PII into HTTP responses, error envelopes, `slog` logs, `telemetry.Event` payloads, or OpenTelemetry spans/metrics.

### Load Benchmark Suite & Documentation

- **BENCH-05** `benchmarks/k6/` provides reproducible `baseline-chat.js`, `streaming-sse.js`, and `README.md` with explicit thresholds (`p(95) < 30ms`, `http_req_failed == 0`), and `app/backend/cmd/benchserver/main.go` builds cleanly with `go build ./...` and serves the real `handler.NewMux` pipeline with graceful shutdown.
- **BENCH-06** Real `k6` load runs (non-streaming and SSE) and Go microbenchmarks are executed and recorded with exact measured figures and execution conditions in `README.md` (Benchmarks table) and `docs/specs/012-k6-benchmark-and-concurrency-tests/proofs.md`, and the final two Phase 2 checkboxes in `README.md` are marked complete.
