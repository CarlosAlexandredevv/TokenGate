# Design: Async Telemetry Pipeline (Spec 010)

## Overview

Spec 010 implements ADR-0002 by decoupling request telemetry persistence from the HTTP proxy hot path using a two-stage asynchronous pipeline:

```
POST /v1/chat/completions (sync or SSE)
    │  Emit(telemetry.Event) [non-blocking bounded channel]
    ▼
telemetry.RedisProducer (background goroutine)
    │  XADD tokengate:telemetry:events MAXLEN ~ <maxLen> * event_id <id> payload <json>
    ▼
Redis Stream (tokengate:telemetry:events)
    │  XREADGROUP / XAUTOCLAIM (consumer group: tokengate-telemetry-workers)
    ▼
cmd/worker -> telemetry.Worker
    ├── Poison / invalid JSON / retry-exhausted ──► XADD tokengate:telemetry:dlq + XACK
    └── Valid batch (size >= BatchSize || FlushInterval)
            │  tx: INSERT INTO telemetry_events (...) ON CONFLICT (event_id) DO NOTHING
            ▼
        PostgreSQL (telemetry_events) ──► XACK (only after COMMIT succeeds)
```

## Key Components

### 1. `internal/telemetry/event.go`
- `Event` struct with strict JSON serialization and zero raw prompt/completion/PII/secret fields.
- `NewEventID()` generates collision-resistant `evt_<32-hex>` IDs using `crypto/rand`.
- `Event.Validate()` validates required identifiers, non-zero timestamp, and non-negative numeric invariants.
- `Emitter` interface (`Emit(Event) bool`) and `NoopEmitter`.

### 2. `internal/telemetry/producer.go`
- `RedisProducer` owns a bounded channel (`BufferSize`, default `4096`) and one background worker goroutine.
- `Emit` takes `RLock`, checks `closed`, and performs a non-blocking `select` into the channel. If full or closed, it increments `dropped` and returns `false` without ever blocking the caller.
- Background goroutine calls `XADD` with `Approx: true` and `MaxLen` under a per-publish timeout (`PublishTimeout`). Redis errors increment `failed` and log a warning without crashing.
- `Close(ctx)` marks `closed = true`, closes the channel so remaining buffered events drain, and waits until either all events finish publishing or `ctx` expires (canceling the in-flight publish context on timeout).

### 3. `internal/telemetry/store.go`
- `Store` interface: `InsertBatch(ctx context.Context, events []Event) error`.
- `PostgresStore` executes a single transaction using `pgx.Batch` with `ON CONFLICT (event_id) DO NOTHING`, guaranteeing idempotency across at-least-once Redis Stream redeliveries.

### 4. `internal/telemetry/worker.go`
- `Worker` manages consumer-group lifecycle (`XGROUP CREATE ... 0 MKSTREAM`, ignoring `BUSYGROUP`).
- Batch accumulation flushes when `len(batch) >= BatchSize` or when `FlushInterval` fires with a non-empty batch.
- Poison messages (missing/invalid JSON payload or `Validate()` error) are immediately written to `DLQStreamKey` and `XACK`'d so they cannot block healthy messages.
- Transient `InsertBatch` failures leave entries un-ACK'd in the PEL and increment per-message failure counts (also consulting `XPENDING` delivery counts for reclaimed entries). Once a message reaches `MaxRetries` failures, it is written to `DLQStreamKey` and `XACK`'d.
- Stale pending entries idle for `>= ClaimMinIdle` are periodically reclaimed via `XAUTOCLAIM` and fed through the exact same parse -> batch -> persist/DLQ pipeline.
- On `ctx.Done()`, `Run` stops polling Redis and flushes any remaining in-memory batch using a fresh bounded `WriteTimeout` context before returning.

### 5. Gateway & Worker Wiring
- `handler.WithTelemetry(emitter)` attaches the emitter to `NewMux` (defaulting to `NoopEmitter`).
- `internal/handler/chat.go` emits telemetry on every exit path (sync + SSE, success + error + rejection + cancellation) and calculates `cost_micro_usd` via `budget.Enforcer` when available.
- `cmd/gateway/main.go` creates `RedisProducer` when `TELEMETRY_ENABLED=true`, and shuts down HTTP server *before* draining `RedisProducer.Close(shutdownCtx)`.
- `cmd/worker/main.go` loads `config.LoadWorker()`, runs `store.Open` + `store.Migrate`, connects Redis with `ReadTimeout > BlockTimeout`, and runs `telemetry.Worker.Run(ctx)` until `SIGINT`/`SIGTERM`.

### 6. Migration `005_create_telemetry_events.sql`
- Adds `telemetry_events` table with `event_id TEXT PRIMARY KEY`, check constraints, nullable `ttft_ms`, and 4 B-tree indexes for dashboard and audit queries.
