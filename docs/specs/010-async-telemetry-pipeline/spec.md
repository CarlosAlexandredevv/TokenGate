# Async Telemetry Pipeline Specification

**Approved**: 2026-12-28 - user: "Fase 2 — Spec 010"

## Problem Statement

TokenGate currently emits request observability only to process stdout structured logs (`slog`). To support historical usage analytics, tenant cost attribution, latency/TTFT percentiles, fallback visibility, and the upcoming Phase 3 observability dashboard without adding database latency or availability coupling to `POST /v1/chat/completions`, request telemetry must be published asynchronously off the hot path to Redis Streams (`XADD`) and persisted in batches to PostgreSQL by a dedicated Go consumer-group worker (`cmd/worker`) per ADR-0002.

## Goals

- [ ] Define a privacy-safe, idempotent telemetry event schema covering both synchronous and SSE streaming requests (`event_id`, `request_id`, `timestamp`, `tenant_id`, `api_key_id`, `model`, `provider`, `stream`, `status_code`, `outcome`, `error_type`, `error_code`, token counts, `usage_source`, `cost_micro_usd`, `latency_ms`, nullable `ttft_ms`, `fallback_count`, `skipped_open_count`, and PII metadata) with zero raw prompts, completion content, PII values, or API key secrets.
- [ ] Implement a non-blocking, bounded-buffer Redis Streams producer (`XADD` with `MAXLEN ~`) wired into the gateway HTTP handler and graceful shutdown sequence, plus a no-op emitter for disabled telemetry or unit tests without Redis.
- [ ] Implement a dedicated Go worker (`cmd/worker` + `internal/telemetry`) consuming from a Redis Streams consumer group (`XGROUP CREATE ... MKSTREAM`, `XREADGROUP`, `XACK`, `XAUTOCLAIM`) with size- and interval-based PostgreSQL batch inserts (`ON CONFLICT (event_id) DO NOTHING`), bounded retries, Dead Letter Queue (DLQ) routing for poison/permanently failing entries, and graceful shutdown draining.
- [ ] Add idempotent SQL migration `005_create_telemetry_events.sql` with query-optimized indexes and full unit/integration tests under `go test -race`.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Read/query HTTP API endpoints for telemetry dashboards (e.g. `GET /admin/telemetry`) | Deferred to Phase 3 observability dashboard specification. |
| OpenTelemetry OTLP traces/metrics export and `k6` load benchmarks | Separate Phase 2 roadmap item immediately following Spec 010. |
| Storing raw prompt text, streamed completions, raw PII matches, or raw API keys | Violates TokenGate privacy and security invariants. |
| Automatic DLQ replay CLI or scheduled redrive job | Operators inspect and replay `tokengate:telemetry:dlq` manually until admin tooling is introduced. |
| Alternative message brokers (Kafka, NATS, SQS) | ADR-0002 selects Redis Streams to avoid extra infrastructure; the `Emitter` interface preserves future swappability. |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Block or fail a `POST /v1/chat/completions` request (sync or SSE) when the telemetry buffer is full or Redis is slow/unreachable | TEL-02, TEL-03 |
| N2 | Include raw prompts, streamed completion deltas, raw PII values, raw API keys, or provider secrets in telemetry events, Redis Stream entries, DLQ entries, or PostgreSQL rows | TEL-01, TEL-11 |
| N3 | `XACK` a Redis Stream telemetry entry before its PostgreSQL batch transaction has committed (except when routing a poison or retry-exhausted entry to the DLQ) | TEL-06, TEL-07 |
| N4 | Duplicate persisted rows when a pending entry is redelivered or reclaimed after a worker crash | TEL-05, TEL-08 |
| N5 | Stall the consumer group indefinitely on malformed JSON, invalid event payloads, or permanently failing messages | TEL-07 |

## External behavior

| Surface | Verified by | Behavior |
| --- | --- | --- |
| `POST /v1/chat/completions` (sync & SSE) | test | Emits one telemetry event per handled request (success, pre-flight rejection, pre-stream error, mid-stream error, client cancellation) without altering HTTP status codes, headers, response bodies, or hot-path latency |
| Redis Stream `tokengate:telemetry:events` | test | Receives `XADD` entries trimmed approximately via `MAXLEN ~` containing `event_id` and JSON `payload` |
| Redis Stream `tokengate:telemetry:dlq` | test | Receives poison/malformed or retry-exhausted entries with `original_id`, `reason`, `attempts`, `payload`, and `failed_at` before original entry is `XACK`'d |
| PostgreSQL table `telemetry_events` | test | Persists batched telemetry rows idempotently via `ON CONFLICT (event_id) DO NOTHING` with indexes on `(created_at DESC)`, `(api_key_id, created_at DESC)`, `(tenant_id, created_at DESC)`, and `(model, created_at DESC)` |
| `cmd/worker` binary | test | Connects to PostgreSQL (running migrations) and Redis, joins consumer group `tokengate-telemetry-workers`, batches writes, reclaims stale pending entries, routes poison/exhausted entries to DLQ, and flushes in-flight batches on `SIGINT`/`SIGTERM` |

## Assumptions & Open Questions

- `Emit(ev Event) bool` accepts events synchronously into a bounded in-memory channel and never accepts a request `context.Context`, so client disconnects (`r.Context()` canceled) still record telemetry for partial streams.
- When `TELEMETRY_ENABLED=false` (or when no emitter option is passed to `handler.NewMux`), `telemetry.NoopEmitter` is used so existing tests and local runs without telemetry continue working unchanged.
- `cost_micro_usd` uses the existing micro-USD integer representation (`1 USD = 1_000_000 micro-USD`) from `internal/budget`. When `budget.Enforcer` is configured, cost is computed for every completed request with non-zero usage (even if the API key has no monthly budget cap); when no enforcer is configured, `cost_micro_usd` defaults to `0`.
- `ttft_ms` is nullable (`*int64` / SQL `BIGINT NULL`): `NULL` for non-streaming requests and streaming requests that fail before emitting a first chunk; non-negative milliseconds for streaming requests that emit at least one chunk.
- On gateway graceful shutdown (`SIGINT`/`SIGTERM`), `http.Server.Shutdown` completes first (finishing in-flight sync and SSE requests), followed by `telemetryProducer.Close(shutdownCtx)` to flush buffered events to Redis before closing the Redis client.
- Open questions: none.

## Answers

- **Q1 (Hot-path backpressure)**: "Use a bounded in-memory channel with non-blocking send; drop with structured warning and atomic counter increment when full, and log-and-continue when Redis XADD fails." -> TEL-02, TEL-03
- **Q2 (Idempotency & ACK ordering)**: "Generate a unique event_id per request at the gateway, batch-insert with ON CONFLICT (event_id) DO NOTHING inside a PostgreSQL transaction, and XACK only after commit succeeds." -> TEL-05, TEL-06
- **Q3 (Poison messages & retries)**: "Route malformed/invalid stream entries directly to the DLQ and XACK; keep transient DB failures un-ACK'd up to MaxRetries (with XAUTOCLAIM for stale pending entries) before moving exhausted entries to the DLQ and XACKing." -> TEL-07, TEL-08

## User Stories

### US-1: Non-Blocking Gateway Telemetry Emission
As an API consumer, I want `POST /v1/chat/completions` (both sync and SSE streaming) to capture rich request telemetry without ever being slowed down or failed by Redis or PostgreSQL hiccups.

### US-2: Durable Batched Persistence via Go Worker
As a platform operator, I want a dedicated Go worker consuming from Redis Streams consumer groups to batch-write telemetry events idempotently into PostgreSQL with graceful shutdown draining.

### US-3: Fault Tolerance, Reclaim, and Dead Letter Queue
As a reliability engineer, I want transient PostgreSQL failures to retry cleanly via pending entry reclaim, while poison or permanently failing messages move to a DLQ so the consumer group never stalls.

---

## Acceptance Criteria

### Event Schema, Privacy & Migration

- **TEL-01** `telemetry.Event` captures `event_id`, `request_id`, `timestamp`, `tenant_id`, `api_key_id`, `api_key_prefix`, `model`, `provider`, `stream`, `status_code`, `outcome`, `error_type`, `error_code`, `prompt_tokens`, `completion_tokens`, `total_tokens`, `usage_source`, `cost_micro_usd`, `latency_ms`, nullable `ttft_ms`, `fallback_count`, `skipped_open_count`, `pii_action`, `pii_entities_count`, and `pii_types`, and never contains raw prompts, completion content, raw PII values, or API key secrets.
- **TEL-02** `RedisProducer.Emit` is strictly non-blocking: when the bounded buffer is full or the producer is closed, it returns `false`, increments the dropped counter, and returns immediately without stalling the caller; when Redis is unreachable or slow, `Emit` still returns immediately while background publish failures increment the failed counter and log a sanitized warning.
- **TEL-03** `RedisProducer.Close(ctx)` stops accepting new events, drains all buffered events to Redis via `XADD` with approximate `MAXLEN ~` trimming until either the buffer is empty or `ctx` expires, and is safe to call multiple times concurrently.

### Gateway Handler Integration

- **TEL-04** `POST /v1/chat/completions` emits a complete `telemetry.Event` across all execution paths: sync success (`stream=false`, `ttft_ms=nil`), SSE streaming success (`stream=true`, `ttft_ms>=0`, `usage_source`), fallback attempts (`fallback_count`, `skipped_open_count`), PII redaction and blocking (`pii_action`, `pii_entities_count`, `pii_types`), rate-limit (`429`) and budget (`402`/`503`) rejections, pre-stream errors, mid-stream errors, and client cancellations (`outcome="canceled"`), while defaulting safely to `NoopEmitter` when unconfigured.

### Worker Consumer Group, Batching, Idempotency & DLQ

- **TEL-05** `telemetry.Worker` creates the consumer group idempotently (`XGROUP CREATE ... 0 MKSTREAM`, ignoring `BUSYGROUP`), accumulates valid events, and flushes to `telemetry.Store.InsertBatch` whenever either `BatchSize` is reached or `FlushInterval` elapses; `PostgresStore.InsertBatch` uses a single transaction with `ON CONFLICT (event_id) DO NOTHING` so redelivered events are idempotent.
- **TEL-06** `telemetry.Worker` calls `XACK` for a batch's Redis Stream IDs **only after** `Store.InsertBatch` returns `nil`; when `InsertBatch` fails, unexhausted entries remain un-ACK'd in the pending entries list (PEL).
- **TEL-07** Malformed/unparseable or invalid stream entries are immediately published to `DLQStreamKey` (with `original_id`, `reason`, `payload`, `failed_at`) and `XACK`'d; valid entries that fail `InsertBatch` `MaxRetries` times are published to `DLQStreamKey` (with `attempts` and error metadata) and `XACK`'d so the consumer group never stalls.
- **TEL-08** Stale pending entries left behind by a crashed consumer are reclaimed via `XAUTOCLAIM` once idle for `ClaimMinIdle` and processed through the same idempotent batch insert / DLQ pipeline.
- **TEL-09** On context cancellation (`SIGINT`/`SIGTERM`), `telemetry.Worker.Run` stops reading new entries, flushes any remaining buffered batch using a bounded shutdown write timeout, `XACK`s committed entries, and returns cleanly.

### SQL Migration, Configuration & Concurrency

- **TEL-10** Embedded migration `005_create_telemetry_events.sql` creates `telemetry_events` idempotently with `event_id TEXT PRIMARY KEY`, non-negative check constraints, nullable `ttft_ms`, and indexes on `(created_at DESC)`, `(api_key_id, created_at DESC)`, `(tenant_id, created_at DESC)`, and `(model, created_at DESC)`.
- **TEL-11** Gateway and worker configuration loaders (`config.LoadFrom` and `config.LoadWorkerFrom`) validate all telemetry settings with safe defaults, never leak `DATABASE_URL` or `REDIS_URL` credentials in errors, and `cmd/worker` builds cleanly alongside `cmd/gateway`.
- **TEL-12** Concurrent producer emission, worker batching/reclaim/DLQ processing, and gateway sync+streaming requests pass `go test -race -count=1 ./...` with zero data races or goroutine leaks.
