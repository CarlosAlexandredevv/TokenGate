# Streaming SSE — Tasks

- [x] **S1 — Provider Streaming Contract & Adapters**: Add `StreamOptions`, `StreamChunk`, `Stream`, `StreamProvider` in `internal/provider/provider.go`; implement `ChatCompletionStream` in `internal/provider/mock.go` and `internal/provider/openai.go` with unit tests.
- [x] **S2 — Fallback & Circuit Breaker Streaming Execution**: Add `ExecuteStream`, `StreamResult`, `StreamOutcome` in `internal/fallback/executor.go` with pre-first-chunk fallback, TTFT timeout, and deferred breaker outcome reporting + unit tests.
- [x] **S3 — HTTP SSE Handler & Governance Reconciliation**: Enable `stream: true` in `internal/handler/chat.go` with SSE flushing, `http.ResponseController` deadline clearing, `stream_options.include_usage` filtering, PII/RPM/TPM/budget reconciliation across all outcomes, structured logging, and comprehensive integration + race tests.
- [x] **S4 — Docs, Proofs & Full CI Verification**: Update `docs/specs/README.md`, `docs/specs/STATE.md`, `README.md`, and record `proofs.md` / `verification.md` after running `gofmt`, `go vet`, `go test -race -v ./...`, and `go build ./...`.
