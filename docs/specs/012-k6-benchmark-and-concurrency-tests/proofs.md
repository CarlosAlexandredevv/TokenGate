# k6 Load Benchmark Suite & Concurrency/PII Integration Tests — Proofs

| Criterion | Test / Proof | Result |
| --- | --- | --- |
| BENCH-01 | `TestBENCH01ConcurrentAtomicBudgetZeroOverspend` (`go test -race`, 64 synchronized goroutines, exact 10/54 split, Redis & store `spent_micro_usd == limit_micro_usd`) | PASS |
| BENCH-02 | `TestBENCH02ConcurrentRPMAndTPMRateLimiting` (`RPM_high_contention` 12/38 split + `TPM_high_contention` 6/34 split, `429` + `Retry-After` + `X-RateLimit-*`) | PASS |
| BENCH-03 | `TestBENCH03ConcurrentCircuitBreakerTransitionsAndFallback` (concurrent `CLOSED -> OPEN -> HALF-OPEN -> OPEN -> HALF-OPEN -> CLOSED`, 0 caller `5xx`) | PASS |
| BENCH-04 | `TestBENCH04ConcurrentPIIGuardrailNonStreamingAndSSEZeroLeakage` (CPF, CNPJ, email, BR phone, Luhn card across `off`/`block`/`redact` in sync & SSE; 0 leaks in HTTP, `slog`, `telemetry.Event`, OTel spans & metrics) | PASS |
| BENCH-05 | `benchmarks/k6/baseline-chat.js`, `streaming-sse.js`, `README.md` + `app/backend/cmd/benchserver/main.go` (`go build ./...`) | PASS |
| BENCH-06 | Real `k6 v2.4.0` runs + Go microbenchmarks recorded below and in `README.md` | PASS |

## Real Measured k6 Benchmark Results

- **Environment:** Linux x86_64 (8 vCPU, Intel Xeon), Go `1.27.3`, `k6 v2.4.0`
- **Target:** `cmd/benchserver` running the full TokenGate `handler.NewMux` stack (virtual key auth, PII guardrail `redact`, RPM/TPM Lua rate limiter, atomic monthly budget Lua enforcer, Redis circuit breaker, fallback executor, and Mock Provider at `0ms` artificial latency) backed by in-process `miniredis/v2` (single-threaded `gopher-lua`, no Docker required).
- **Load profile:** 8 looping VUs (zero sleep) for 15s per scenario.

| Scenario | Requests | Throughput | Error Rate | Checks | Avg | P50 (Med) | P90 | P95 | TTFB P95 | Thresholds |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Non-streaming (`baseline-chat.js`) | 10,833 | 721.91 req/s | 0.00% (0/10,833) | 100.00% (32,499/32,499) | 10.92 ms | 10.07 ms | 17.30 ms | **19.90 ms** | 19.79 ms | PASS (`p(95) < 30ms`, `rate == 0`) |
| SSE streaming (`streaming-sse.js`) | 11,830 | 788.28 req/s | 0.00% (0/11,830) | 100.00% (35,490/35,490) | 10.02 ms | 9.33 ms | 15.54 ms | **17.66 ms** | **10.46 ms** | PASS (`p(95) < 30ms`, `TTFB p(95) < 20ms`, `rate == 0`) |

## Go In-Process Microbenchmarks

Command: `go test -bench=BenchmarkChatCompletions -benchmem -benchtime=2s -run='^$' ./internal/handler`

```text
BenchmarkChatCompletionsNonStreaming-8      1449    1526187 ns/op    1354884 B/op    5313 allocs/op
BenchmarkChatCompletionsSSEStreaming-8      1677    1437301 ns/op    1365489 B/op    5381 allocs/op
```
