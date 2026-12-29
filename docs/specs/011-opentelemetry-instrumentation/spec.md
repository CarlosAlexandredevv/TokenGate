# OpenTelemetry Instrumentation Specification

**Approved**: 2026-12-29 - user: "Fase 2 — Spec 011"

## Problem Statement

TokenGate emits structured JSON logs (`slog`) and persists asynchronous request telemetry events to PostgreSQL via Redis Streams (Spec 010), but lacks standardized distributed tracing and real-time operational metrics. To provide end-to-end latency breakdown across auth, PII guardrails, rate limiting, atomic budgeting, provider fallback/circuit-breaker execution, SSE streaming, and telemetry worker batch flushes—while remaining zero-overhead by default in tests and local development—TokenGate must be instrumented with the official OpenTelemetry Go SDK (`go.opentelemetry.io/otel`).

## Goals

- [ ] Provide a dedicated `internal/observability` package configuring OpenTelemetry traces and metrics via standard `OTEL_*` environment variables, defaulting to disabled/noop with zero external network calls and graceful `Shutdown(ctx)` wired into both `cmd/gateway` and `cmd/worker`.
- [ ] Emit W3C TraceContext-propagated distributed trace spans across `POST /v1/chat/completions` (linking `X-Request-Id`), virtual key auth, PII guardrail, rate limit, budget, fallback/provider attempts + circuit breaker state, SSE streaming lifecycle, and telemetry worker batch flush / PostgreSQL insert (with W3C `trace.Link` back to gateway requests).
- [ ] Export essential operational metrics for requests, gateway & upstream latency histograms, token consumption, provider fallbacks, rate-limit/budget/PII guardrail events, circuit breaker transitions & state gauge, and telemetry worker consumption/flush/DB error/retry/DLQ counts.
- [ ] Enforce strict privacy and security invariants ensuring raw API keys, Bearer tokens, credentials, prompt/completion text, and raw PII values are never recorded in any span or metric attribute.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Shipping a bundled Jaeger, Tempo, Prometheus, or OTel Collector stack in `docker-compose.yml` | Operators connect any OTLP-compatible backend (Grafana Cloud, Tempo, Datadog, Honeycomb, local Collector) via `OTEL_EXPORTER_OTLP_ENDPOINT`. |
| `k6` load benchmarks and high-concurrency stress suites | Covered in the immediately following Spec 012. |
| Recording prompt or completion payloads as span attributes or OTel GenAI prompt events | Violates TokenGate's strict privacy and non-PII invariants. |
| Instrumenting `GET /healthz` or `/admin/keys` with high-cardinality metrics | Focused on the `POST /v1/chat/completions` hot path and async telemetry worker; admin endpoints remain covered by structured audit logs. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Perform external network calls or spawn background exporter goroutines when `OTEL_ENABLED=false` (default) or when both exporters are `none` | OTEL-01 |
| N2 | Record raw API keys, Bearer tokens, key hashes, database/Redis credentials, prompt/completion message contents, or raw PII values in any span name, span attribute, span event, or metric attribute | OTEL-08 |
| N3 | Break SSE streaming (`http.ResponseController` flush / write deadline) or alter HTTP status codes, headers, or response envelopes when HTTP tracing middleware is active | OTEL-04, OTEL-05 |
| N4 | Mutate global OpenTelemetry providers during unit tests in a way that causes data races under `go test -race` | OTEL-03, OTEL-08 |

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| `OTEL_*` environment variables (`cmd/gateway` and `cmd/worker`) | test | Defaults to disabled/noop (`OTEL_ENABLED=false`); supports `otlp` (`http/protobuf` and `grpc`), `stdout`, and `none` exporters, sampling ratio, service name/version, and metric export interval |
| `POST /v1/chat/completions` (sync & SSE) | test | Extracts incoming W3C `traceparent`/`baggage`, links `X-Request-Id` as `request.id`, emits root server span and stage child spans, records request/latency/token/guardrail/fallback/breaker metrics, and attaches `traceparent` to emitted `telemetry.Event` records |
| `cmd/worker` telemetry batch consumer | test | Emits `tokengate.worker.flush_batch` (`SpanKindConsumer`) with W3C `trace.Link`s to originating gateway spans, `tokengate.worker.db.insert_batch` (`SpanKindClient`), and worker operational metrics |
| Graceful shutdown (`SIGINT`/`SIGTERM`) | test | Both `cmd/gateway` and `cmd/worker` flush and shut down configured OpenTelemetry tracer and meter providers within a bounded timeout |

## Assumptions & Open Questions

- Dependency injection (`handler.WithObservability`, `fallback.Config.Observability`, `breaker.Config.Observability`, `telemetry.WorkerConfig.Observability`) defaults to `observability.Noop()` when omitted, keeping all existing call sites and tests backward-compatible and race-free.
- `telemetry.Event` gains an optional `traceparent` JSON field (`omitempty`) so the async telemetry worker can correlate batch flushes to originating gateway traces via OpenTelemetry span links without altering PostgreSQL table schemas.
- Open questions: none.

## Answers

- **Q1 (Default mode & zero overhead)**: "Disabled/noop by default via `OTEL_ENABLED=false`; when enabled, support OTLP HTTP (`http/protobuf`), OTLP gRPC (`grpc`), and `stdout` exporters with graceful shutdown." -> OTEL-01, OTEL-02
- **Q2 (Cross-process trace correlation to worker)**: "Inject W3C `traceparent` into `telemetry.Event` (optional `omitempty` field) and attach valid contexts as `trace.Link`s on `tokengate.worker.flush_batch`." -> OTEL-04, OTEL-07
- **Q3 (Privacy guarantee)**: "Never record secrets, raw keys/hashes, credentials, prompt/completion contents, or raw PII values; enforce with an automated no-leak test scanning all exported spans and metrics." -> OTEL-08

## User Stories

### US-1: Zero-Overhead Opt-In OpenTelemetry Configuration
As a developer and operator, I want OpenTelemetry tracing and metrics to be disabled/noop by default in tests and local runs, and cleanly configurable via standard `OTEL_*` environment variables (OTLP HTTP, OTLP gRPC, or stdout) in staging/production with graceful shutdown.

### US-2: End-to-End Request & Pipeline Tracing
As an SRE, I want every `POST /v1/chat/completions` request (sync and SSE) to propagate W3C `traceparent`, link `X-Request-Id`, and break down latency across auth, PII guardrail, rate limit, budget, provider/fallback attempts, circuit breaker, SSE streaming, and async worker batch persistence.

### US-3: Operational Metrics Without Privacy Leaks
As a platform engineer, I want bounded-cardinality Prometheus/OTLP metrics covering requests, latency, tokens, fallbacks, guardrails, circuit breakers, and worker health, with hard guarantees that no secrets or PII ever leak into telemetry.

---

## Acceptance Criteria

### SDK Configuration & Lifecycle

- **OTEL-01** `observability.DefaultConfig` and `observability.Setup` default to disabled/noop (`Enabled() == false`), start zero background goroutines, make zero network calls, handle nil receivers safely, and return `nil` on `Shutdown(ctx)`.
- **OTEL-02** `config.LoadFrom` and `config.LoadWorkerFrom` parse and validate `OTEL_ENABLED`, `OTEL_SERVICE_NAME` (defaulting to `tokengate-gateway` / `tokengate-worker`), `OTEL_SERVICE_VERSION`, `OTEL_TRACES_EXPORTER` (`none`/`otlp`/`stdout`), `OTEL_METRICS_EXPORTER` (`none`/`otlp`/`stdout`), `OTEL_EXPORTER_OTLP_PROTOCOL` (`http/protobuf`/`grpc`), `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_INSECURE`, `OTEL_TRACES_SAMPLER_ARG`, and `OTEL_METRIC_EXPORT_INTERVAL`, rejecting invalid configurations cleanly.
- **OTEL-03** `observability.NewForTesting` supports injected in-memory span exporters (`tracetest.NewInMemoryExporter`) and manual metric readers (`sdkmetric.NewManualReader`) without mutating global providers, and all 16 gateway and worker metric instruments record expected values cleanly.

### Distributed Tracing & Metrics

- **OTEL-04** `POST /v1/chat/completions` extracts incoming W3C `traceparent`/`baggage` headers, creates root server span `POST /v1/chat/completions` with `request.id` (`X-Request-Id`) and `http.response.status_code`, emits child spans `tokengate.auth`, `tokengate.pii`, `tokengate.ratelimit`, `tokengate.budget`, `tokengate.fallback.execute`, and `tokengate.provider.attempt` under the same trace ID, and populates `telemetry.Event.TraceParent`.
- **OTEL-05** Provider fallback, circuit breaker transitions/state, and SSE streaming emit `tokengate.provider.attempt` (with `attempt.index`, `provider.name`, `circuit_breaker.state`, `fallback.reason`), `tokengate.stream` (with `stream.ttft_ms`, `stream.duration_ms`, `stream.chunk_count`, token usage, and `stream.outcome`), and corresponding metrics (`tokengate.fallbacks.total`, `tokengate.circuit_breaker.transitions.total`, `tokengate.circuit_breaker.state`, `tokengate.upstream.duration`, `tokengate.requests.total`, `tokengate.tokens.total`).
- **OTEL-06** Auth rejections (`401`/`503`), PII blocks/redactions (`422`/`200`), rate-limit rejections (`429`), and budget rejections (`402`/`503`) record error statuses on their respective spans and increment `tokengate.requests.total`, `tokengate.pii.events.total`, `tokengate.ratelimit.rejections.total`, and `tokengate.budget.rejections.total`.
- **OTEL-07** `telemetry.Worker` emits `tokengate.worker.flush_batch` (`SpanKindConsumer`, with W3C `trace.Link`s extracted from `Event.TraceParent`) and `tokengate.worker.db.insert_batch` (`SpanKindClient`), and records `tokengate.worker.events.consumed.total`, `tokengate.worker.events.persisted.total`, `tokengate.worker.events.dlq.total`, `tokengate.worker.batch.flush.duration`, `tokengate.worker.db.errors.total`, and `tokengate.worker.retries.total`.

### Privacy & Security Invariant

- **OTEL-08** Passing sensitive virtual API keys, invalid Bearer tokens, and prompts containing raw PII (email, CPF, phone) through the full gateway pipeline never leaks any raw key, key hash, prompt phrase, or raw PII value into any exported span name, attribute, event, or metric attribute, verified under `go test -race -count=1 ./...`.
