# OpenTelemetry Instrumentation — Design

## Architecture Overview

A dedicated `app/backend/internal/observability` package encapsulates all OpenTelemetry SDK wiring, exporter construction, W3C propagation, and metric instrument definitions:

- `internal/observability/config.go`: `Config` struct, defaults (`Enabled: false`), and strict validation for exporters (`none`, `otlp`, `stdout`), OTLP protocol (`http/protobuf`, `grpc`), endpoint URL/host:port, sampling ratio `[0.0, 1.0]`, and metric export interval.
- `internal/observability/otel.go`: `Provider` wrapper around `trace.TracerProvider`, `metric.MeterProvider`, `propagation.TextMapPropagator` (W3C `TraceContext` + `Baggage`), and `*Instruments`. Provides `Setup(ctx, cfg)`, `Noop()`, `NewForTesting(tp, mp)`, and `Shutdown(ctx)`.
- `internal/observability/instruments.go`: Pre-initialized metric instruments with typed recording helpers enforcing bounded cardinality and excluding sensitive data.

## Span Hierarchy

```
POST /v1/chat/completions (SpanKindServer; extracts W3C traceparent; attrs: http.*, request.id)
├── tokengate.auth (attrs: auth.outcome, virtual_key.id, tenant.id)
├── tokengate.pii (attrs: pii.policy, pii.action, pii.detection_count, pii.types)
├── tokengate.ratelimit (attrs: ratelimit.allowed, fail_open, limited_by, remaining_*)
├── tokengate.budget (attrs: budget.enforced, allowed, reserved_micro_usd, soft_limit_alert)
├── tokengate.fallback.execute (attrs: llm.model, llm.streaming, provider.selected, fallback.count)
│   └── tokengate.provider.attempt (SpanKindClient; attrs: attempt.index, provider.name, circuit_breaker.*, fallback.reason, upstream.duration_ms)
└── tokengate.stream (SSE only; attrs: stream.ttft_ms, stream.duration_ms, stream.chunk_count, llm.usage.*, stream.outcome)

[Async Redis Stream boundary via Event.TraceParent]
tokengate.worker.flush_batch (SpanKindConsumer; W3C trace.Links from batch events)
└── tokengate.worker.db.insert_batch (SpanKindClient; db.system=postgresql, db.operation=INSERT)
```

## Metric Catalog

| Metric | Type | Unit | Attributes |
| --- | --- | --- | --- |
| `tokengate.requests.total` | Int64Counter | `{request}` | `provider`, `model`, `status_code`, `status_class`, `streaming`, `outcome` |
| `tokengate.request.duration` | Float64Histogram | `s` | `provider`, `model`, `status_class`, `streaming` |
| `tokengate.upstream.duration` | Float64Histogram | `s` | `provider`, `model`, `streaming`, `outcome` |
| `tokengate.tokens.total` | Int64Counter | `{token}` | `provider`, `model`, `token_type` (`prompt`/`completion`/`total`) |
| `tokengate.fallbacks.total` | Int64Counter | `{fallback}` | `from_provider`, `to_provider`, `reason` |
| `tokengate.ratelimit.rejections.total` | Int64Counter | `{rejection}` | `limited_by`, `model` |
| `tokengate.budget.rejections.total` | Int64Counter | `{rejection}` | `reason`, `model` |
| `tokengate.pii.events.total` | Int64Counter | `{event}` | `action`, `pii_type` |
| `tokengate.circuit_breaker.transitions.total` | Int64Counter | `{transition}` | `provider`, `from_state`, `to_state` |
| `tokengate.circuit_breaker.state` | Int64Gauge | `{state}` | `provider`, `state` (`0`=closed, `1`=half-open, `2`=open) |
| `tokengate.worker.events.consumed.total` | Int64Counter | `{event}` | `source` (`stream`/`reclaim`) |
| `tokengate.worker.events.persisted.total` | Int64Counter | `{event}` | — |
| `tokengate.worker.events.dlq.total` | Int64Counter | `{event}` | `reason` (`malformed`/`persist_failed`) |
| `tokengate.worker.batch.flush.duration` | Float64Histogram | `s` | `outcome` (`success`/`error`) |
| `tokengate.worker.db.errors.total` | Int64Counter | `{error}` | — |
| `tokengate.worker.retries.total` | Int64Counter | `{retry}` | — |

## SSE Streaming Compatibility

`statusRecorder` in `internal/handler/otel.go` implements `Unwrap() http.ResponseWriter`, preserving `http.NewResponseController(w)` support for `Flush()` and `SetWriteDeadline()` required by SSE streaming.
