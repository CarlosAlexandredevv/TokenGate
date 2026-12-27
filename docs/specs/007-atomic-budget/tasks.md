# Atomic Monthly Budget Enforcement Tasks

**Approved**: 2026-12-26 - user: "sim"
**Slice gate**: `cd app/backend && go test -v ./internal/config ./internal/store ./internal/apikey ./internal/budget ./internal/handler ./cmd/gateway`
**Run config**: `cd app/backend && go test -v ./internal/config`
**Run store**: `cd app/backend && go test -v ./internal/store`
**Run apikey**: `cd app/backend && go test -v ./internal/apikey`
**Run budget**: `cd app/backend && go test -v ./internal/budget`
**Run handler**: `cd app/backend && go test -v ./internal/handler`
**Run gateway**: `cd app/backend && go test -v ./cmd/gateway`
**Build**: `cd app/backend && go vet ./... && go test -v ./... && go build ./...`

## Slices

- [x] **S1** Budget config, migration `003`, persistence, Admin API, effective budget, and pricing math/cache - BUD-01..06
  Where: `app/backend/internal/config/config.go`, `app/backend/internal/store/migrations/003_add_atomic_budget.sql`, `app/backend/internal/apikey/apikey.go`, `app/backend/internal/apikey/postgres.go`, `app/backend/internal/handler/admin.go`, `app/backend/internal/budget/budget.go`, `app/backend/internal/budget/pricing.go`, `app/backend/internal/budget/postgres.go` (and corresponding `*_test.go`)
- [x] **S2** Atomic Redis Lua budget enforcer (`reserveScript`, `hydrateScript`, epoch guard, concurrency, rollover) - BUD-07, BUD-08, BUD-14
  Where: `app/backend/internal/budget/enforcer.go`, `app/backend/internal/budget/enforcer_test.go`
- [x] **S3** Chat completion budget enforcement (`402`, `503` fail-closed, headers, pre-flight ordering, TPM refund on reject) and gateway wiring - BUD-09, BUD-10, BUD-15
  Where: `app/backend/internal/handler/health.go`, `app/backend/internal/handler/chat.go`, `app/backend/cmd/gateway/main.go` (and `handler`/`gateway` tests)
- [x] **S4** Post-response reconciliation, refund on upstream failure, single-shot 80% soft-limit alert, and non-fatal reconcile errors - BUD-11, BUD-12, BUD-13, BUD-16
  Where: `app/backend/internal/budget/enforcer.go`, `app/backend/internal/handler/chat.go` (and `budget`/`handler` tests)

## Handoff

The feature's live state, written as it happens - a compaction gives no warning.

**Settled mid-build:** none
**Dispatched:** Verifier at `b07a29e` (returned - FAIL, 1 finding)
**Walked:** none
