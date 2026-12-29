# k6 Load Benchmark Suite & Concurrency/PII Integration Tests — Tasks

## Slice 1 — SDD Spec & Concurrency/PII Tests
- [x] Create `docs/specs/012-k6-benchmark-and-concurrency-tests/` (`spec.md`, `design.md`, `tasks.md`) and validate with `validate_spec.py`.
- [x] Implement `app/backend/internal/handler/concurrency_pii_test.go` covering `BENCH-01` through `BENCH-04`.
- [x] Implement `app/backend/internal/handler/benchmark_test.go` for Go microbenchmarks.

## Slice 2 — Local Benchmark Server & k6 Suite
- [x] Implement `app/backend/cmd/benchserver/main.go` (real `handler.NewMux` + `miniredis/v2` + Mock Provider).
- [x] Implement `benchmarks/k6/baseline-chat.js`, `benchmarks/k6/streaming-sse.js`, and `benchmarks/k6/README.md`.

## Slice 3 — Real Benchmark Execution, Docs & Verification
- [x] Run `cmd/benchserver` and execute real `k6` runs (`baseline-chat.js` and `streaming-sse.js`) + Go microbenchmarks.
- [x] Record exact measured results & execution conditions in `README.md` and `docs/specs/012-k6-benchmark-and-concurrency-tests/proofs.md`.
- [x] Update `README.md` roadmap checkboxes, `docs/specs/STATE.md`, `docs/specs/README.md`, and `verification.md`.
- [x] Run full local gate (`validate_spec.py`, `gofmt`, `go vet`, `go test -race -count=1 ./...`, `go build ./...`).
