# Async Telemetry Pipeline — Proofs

| Criterion | Test / Proof | Result |
| --- | --- | --- |
| TEL-01 | `TestTEL01EventValidationAndNoopEmitter` & `TestTEL04GatewayHandlerEmitsTelemetryAcrossAllPaths` | PASS |
| TEL-02 | `TestTEL02TEL03ProducerNonBlockingBackpressureAndCloseDrain/non-blocking_drop_when_buffer_is_full_under_slow_Redis` & `.../redis_outage_increments_Failed_without_blocking_Emit` | PASS |
| TEL-03 | `TestTEL02TEL03ProducerNonBlockingBackpressureAndCloseDrain/publishes_events_via_XADD_and_drains_on_Close` | PASS |
| TEL-04 | `TestTEL04GatewayHandlerEmitsTelemetryAcrossAllPaths/*` (sync, SSE, fallback, PII redact/block, 429, 402, mid-stream error, client cancel, end-to-end RedisProducer) | PASS |
| TEL-05 | `TestTEL05TEL06WorkerBatchingAckAndIdempotency` | PASS |
| TEL-06 | `TestTEL05TEL06WorkerBatchingAckAndIdempotency` & `TestTEL06TEL07WorkerPoisonAndRetryDLQ/DB_failures_leave_entries_un-ACKed_until_MaxRetries_then_move_to_DLQ` | PASS |
| TEL-07 | `TestTEL06TEL07WorkerPoisonAndRetryDLQ/*` | PASS |
| TEL-08 | `TestTEL08WorkerReclaimsStalePendingFromCrashedConsumer` | PASS |
| TEL-09 | `TestTEL09WorkerGracefulShutdownFlushesInFlightBatch` | PASS |
| TEL-10 | `TestTEL10TelemetryEventsMigration` | PASS |
| TEL-11 | `TestTEL11GatewayTelemetryConfig` & `TestTEL11LoadWorkerFrom` & `go build ./...` (`cmd/gateway`, `cmd/worker`) | PASS |
| TEL-12 | `TestTEL12ConcurrentEndToEndProducerAndWorker` & full `go test -race -count=1 ./...` | PASS |
