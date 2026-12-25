# STATE

## Decisions

### AD-001
- **Decision**: Use `github.com/redis/go-redis/v9` as the shared Redis client for TokenGate.
- **Reason**: First-class support for Lua scripts (`EVAL`/`EVALSHA`), Redis Streams (`XADD`/`XREADGROUP`), timeouts, pooling, and context propagation, matching both Phase 1 circuit breaker and Phase 2 rate limiting/budget/telemetry plans (consistent with `docs/adr/0001-go-stdlib-first.md`).
- **Trade-off**: Introduces our first third-party Go dependency module instead of maintaining a hand-rolled RESP client.
- **Scope**: `app/backend/` Redis-backed components (circuit breaker, rate limiter, atomic budget, telemetry producer/worker).
- **Date**: 2026-12-25
- **Status**: active

## Testing

> From `AGENTS.md` and `.github/workflows/ci.yml` - confirmed by the user with tasks approval. Local Windows host has no `gcc`, so `-race` runs automatically when `gcc` is present (including Linux CI in `ci.yml`).

| Code layer | Test type | Depth | Location | Command |
| --- | --- | --- | --- | --- |
| Core packages (`fallback`, `breaker`, `provider`) | unit + race | 1:1 to criteria; state transitions, concurrency, edge cases (`miniredis/v2` for Lua/Redis) | `app/backend/internal/*/*_test.go` | `go test -race -v ./internal/...` |
| HTTP handlers (`handler`) | unit / httptest | happy, fallback, error envelopes, headers, structured log assertions | `app/backend/internal/handler/*_test.go` | `go test -race -v ./internal/handler` |
| Config (`config`) | unit | defaults, bounds, invalid formats, duplicate/security redaction | `app/backend/internal/config/*_test.go` | `go test -race -v ./internal/config` |
| Whole repo gate | format + vet + race test + build | matches `.github/workflows/ci.yml` | `app/backend/` | `gofmt -l . ; go vet ./... ; go test -race -v ./... ; go build ./...` |

## Handoff

- **Feature**: `docs/specs/003-fallback-and-circuit-breaker/`
- **Phase / Slice**: Specify (awaiting spec approval)
- **Completed**: none
- **In-progress**: `docs/specs/003-fallback-and-circuit-breaker/spec.md`
- **Next step**: Present `spec.md` for user approval, then proceed to Design and Tasks.
- **Blockers**: none
- **Uncommitted files**: `docs/specs/STATE.md`, `docs/specs/003-fallback-and-circuit-breaker/spec.md`
- **Branch**: `main` (create feature branch before committing)
