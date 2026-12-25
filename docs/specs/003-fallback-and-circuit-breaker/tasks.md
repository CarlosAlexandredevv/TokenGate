# Fallback Chains and Redis-Backed Circuit Breaker Tasks

**Approved**: 2026-12-25 - user: "sim"
**Slice gate**: `cd app/backend && (command -v gcc >/dev/null 2>&1 && go test -race -v ./internal/provider ./internal/fallback ./internal/breaker ./internal/handler ./internal/config || go test -v ./internal/provider ./internal/fallback ./internal/breaker ./internal/handler ./internal/config)`
**Run all**: `cd app/backend && (command -v gcc >/dev/null 2>&1 && go test -race -v ./internal/provider ./internal/fallback ./internal/breaker ./internal/handler ./internal/config || go test -v ./internal/provider ./internal/fallback ./internal/breaker ./internal/handler ./internal/config)`
**Build**: `cd app/backend && test -z "$(gofmt -l .)" && go vet ./... && (command -v gcc >/dev/null 2>&1 && go test -race -v ./... || go test -v ./...) && go build ./...`

## Slices

- [x] **S1** Named Mock provider, ordered fallback executor core (happy path, retryable failover, per-attempt timeout vs parent deadline, exhausted error), and `handler.NewMuxWithExecutor` (`NewMux` preserved) - FB-01, FB-02, FB-03, FB-07
  Where: `app/backend/internal/provider/mock.go`, `app/backend/internal/fallback/executor.go`, `app/backend/internal/fallback/executor_test.go`, `app/backend/internal/handler/health.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/chat_test.go`
- [x] **S2** Non-retryable `4xx` / `context.Canceled` stop guards and `X-Gateway-*` + `skipped_open_count` observability - FB-04, FB-05, OBS-01, OBS-02
  Where: `app/backend/internal/fallback/executor.go`, `app/backend/internal/fallback/executor_test.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/chat_test.go`
- [x] **S3** Redis-backed circuit breaker core (`go-redis/v9` + `miniredis/v2`), `cb:{provider}` hash, and atomic Lua state transitions (`CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED` / `OPEN`) - CB-01, CB-02, CB-03, CB-06, CB-07, CB-08
  Where: `app/backend/go.mod`, `app/backend/go.sum`, `app/backend/internal/breaker/breaker.go`, `app/backend/internal/breaker/breaker_test.go`
- [x] **S4** Circuit breaker concurrency (`HALF-OPEN` single-probe lease), non-retryable probe release, fail-open on Redis error with `500ms` Allow cap, transition logging, and `503 all_providers_unavailable` handler path - CB-04, CB-05, CB-09, CB-10, FB-06
  Where: `app/backend/internal/breaker/breaker.go`, `app/backend/internal/breaker/breaker_test.go`, `app/backend/internal/fallback/executor.go`, `app/backend/internal/fallback/executor_test.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/chat_test.go`
- [x] **S5** Fallback & circuit-breaker config parsing/validation (`FALLBACK_CHAIN`, `FALLBACK_TARGET_<NAME>_*`, `ATTEMPT_TIMEOUT`, `CB_*`), `cmd/gateway/main.go` wiring (Redis timeouts + dynamic `WriteTimeout`), and `.env.example` - FB-08
  Where: `app/backend/internal/config/config.go`, `app/backend/internal/config/config_test.go`, `app/backend/cmd/gateway/main.go`, `.env.example`

## Handoff

**Settled mid-build:** none
**Dispatched:** Verifier at `d6f185f80144f7086ffba5b5b473f2a38049105c` (returned: FAIL, 4 findings)
**Walked:** none
