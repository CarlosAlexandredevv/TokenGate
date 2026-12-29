# k6 Load Benchmark Suite & Concurrency/PII Integration Tests — Design

## Architecture Overview

Spec 012 adds three cohesive layers without introducing any new Go dependencies:

1. **Full-Pipeline Concurrency & PII Integration Tests** (`app/backend/internal/handler/concurrency_pii_test.go`):
   - Wires the real `handler.NewMux` with `miniredis/v2`, `ratelimit.NewRedisLimiter`, `budget.NewRedisEnforcer`, `breaker.NewRedisBreaker`, `fallback.New`, `recordingEmitter`, and in-memory OpenTelemetry providers (`newTestObservability`).
   - Uses a channel start barrier (`close(start)`) across goroutines to maximize real lock/Lua contention deterministically without flaky sleeps.
   - Uses a thread-safe `slog` JSON buffer wrapper (`syncBuffer`) so concurrent request logs can be asserted for zero PII leakage under `-race`.

2. **Go In-Process Microbenchmarks** (`app/backend/internal/handler/benchmark_test.go`):
   - `BenchmarkChatCompletionsNonStreaming` and `BenchmarkChatCompletionsSSEStreaming` benchmark the full `handler.NewMux` pipeline with `httptest.ResponseRecorder` and `miniredis/v2` for quick regression tracking via `go test -bench=. -benchmem ./internal/handler`.

3. **Self-Contained Benchmark Server & k6 Suite** (`app/backend/cmd/benchserver/main.go` + `benchmarks/k6/`):
   - `cmd/benchserver` boots an in-process `miniredis.Run()` instance, wires the real `handler.NewMux` (auth, PII guardrail, RPM/TPM limiter, atomic budget, circuit breaker, fallback executor, Mock Provider), seeds a configurable virtual API key (`BENCH_API_KEY`, default `sk-gw-bench-local-key`), and listens on `BENCH_ADDR` (default `127.0.0.1:18080`).
   - `benchmarks/k6/baseline-chat.js` and `benchmarks/k6/streaming-sse.js` target `BASE_URL` (default `http://127.0.0.1:18080`), making the exact same scripts usable against either `cmd/benchserver` or a full Docker Compose `cmd/gateway` stack.

## Key Design Decisions

- **No new Go dependencies**: Reuses `github.com/alicebob/miniredis/v2` already present in `go.mod`.
- **Deterministic circuit-breaker timing**: Uses an injectable atomic clock on `breaker.Config{Now: ...}` plus `miniredis.FastForward` so `CLOSED -> OPEN -> HALF-OPEN -> CLOSED` transitions run in milliseconds without real wall-clock waits.
- **Strict PII zero-leakage scanning**: Serializes every captured `slog` line, `telemetry.Event` JSON, OTel span (name, attributes, events), and OTel metric attribute into strings and asserts none of the 5 raw PII tokens appear anywhere.
