# 0002 — Redis Streams in Go for async telemetry

- **Status:** Accepted
- **Date:** 2026-12-25

## Context

Detailed request telemetry (latency, token counts, cost, fallbacks, PII flags, errors) must be persisted to PostgreSQL **off the hot path**, so database hiccups never block or fail proxied LLM requests. Redis is already required for rate limiting, atomic budget enforcement, and distributed circuit breaking.

## Decision

Publish telemetry events from the Go gateway to a **Redis Stream** (`XADD`) and consume them with a dedicated Go worker (`cmd/worker`) using consumer groups (`XREADGROUP` / `XACK`) that batch-writes to PostgreSQL.

## Alternatives Considered

- **BullMQ (Node.js):** Mature job queue, but introduces a second backend runtime and extra operational complexity solely for background telemetry writes.
- **Kafka / RabbitMQ:** Stronger durability and throughput at massive scale, but unnecessary infrastructure overhead for the current scope and single-command `docker compose up` experience.
- **In-memory Go channel:** Zero infra, but loses queued events on crash/restart.

## Consequences

- Single backend language (Go) and no extra broker beyond Redis.
- Consumer groups provide retries and backpressure without slowing down `POST /v1/chat/completions`.
- For very high durability requirements later, the publisher interface can be swapped to Kafka or SQS without touching HTTP handlers.
