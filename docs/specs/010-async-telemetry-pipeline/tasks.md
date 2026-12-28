# Tasks: Async Telemetry Pipeline (Spec 010)

- [x] **S1 — Spec, Migration & Config**: Write `docs/specs/010-async-telemetry-pipeline/`, add `005_create_telemetry_events.sql` + migration tests, and add gateway + worker telemetry configuration in `internal/config`.
- [x] **S2 — Telemetry Package (Event, Producer, Store, Worker)**: Implement `internal/telemetry/{event,producer,store,worker}.go` with non-blocking bounded producer, PostgreSQL idempotent batch store, consumer-group worker, `XAUTOCLAIM` reclaim, retry/DLQ, and graceful shutdown.
- [x] **S3 — Gateway Wiring & Worker Binary**: Wire `handler.WithTelemetry` into `internal/handler/{health,chat}.go` (sync + SSE + all rejection/error/cancel paths), wire `RedisProducer` into `cmd/gateway/main.go`, and implement `cmd/worker/main.go`.
- [x] **S4 — Comprehensive Tests, Docs & Verification**: Add full unit/integration tests under `-race` (`internal/telemetry`, `internal/handler`, `internal/config`, `internal/store`), update `docs/specs/README.md`, `docs/specs/STATE.md`, `README.md`, write `proofs.md` & `verification.md`, and verify all CI checks pass.
