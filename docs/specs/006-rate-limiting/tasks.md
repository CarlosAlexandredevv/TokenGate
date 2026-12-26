# Rate Limiting (RPM/TPM) Tasks

**Approved**: 2026-12-26 - user: "pode seguir"
**Slice gate**: `cd app/backend && go test -v ./internal/config ./internal/store ./internal/apikey ./internal/ratelimit ./internal/handler ./cmd/gateway`
**Run config**: `cd app/backend && go test -v ./internal/config`
**Run store**: `cd app/backend && go test -v ./internal/store`
**Run apikey**: `cd app/backend && go test -v ./internal/apikey`
**Run ratelimit**: `cd app/backend && go test -v ./internal/ratelimit`
**Run handler**: `cd app/backend && go test -v ./internal/handler`
**Run gateway**: `cd app/backend && go test -v ./cmd/gateway`
**Build**: `cd app/backend && go vet ./... && go test -v ./... && go build ./...`

## Slices

- [x] **S1** Per-key limit config, SQL migration, persistence, Admin API, and effective limit resolution - RL-01..05
  Where: `app/backend/internal/config/config.go`, `app/backend/internal/store/migrations/002_add_api_key_rate_limits.sql`, `app/backend/internal/apikey/apikey.go`, `app/backend/internal/apikey/postgres.go`, `app/backend/internal/handler/admin.go`, `app/backend/internal/ratelimit/limits.go` (and corresponding `*_test.go`)
- [x] **S2** Atomic Redis Lua RPM/TPM limiter and deterministic prompt token estimator - RL-06, RL-07, RL-11
  Where: `app/backend/internal/ratelimit/limiter.go`, `app/backend/internal/ratelimit/limiter_test.go`
- [x] **S3** Chat completion enforcement (`429`, headers, pre-flight ordering, single RPM across fallbacks) and gateway wiring - RL-08..10, RL-16
  Where: `app/backend/internal/handler/health.go`, `app/backend/internal/handler/chat.go`, `app/backend/cmd/gateway/main.go` (and `handler`/`gateway` tests)
- [x] **S4** Post-response TPM reconciliation, upstream failure refund, and Redis fail-open resilience - RL-12..15
  Where: `app/backend/internal/ratelimit/limiter.go`, `app/backend/internal/handler/chat.go` (and `ratelimit`/`handler` tests)

## Handoff

The feature's live state, written as it happens - a compaction gives no warning.

**Settled mid-build:** none
**Dispatched:** Verifier at `b589855` (returned - PASS, 0 findings)
**Walked:** none
