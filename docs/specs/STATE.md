# STATE

## Decisions

### AD-001
- **Decision**: Use `github.com/redis/go-redis/v9` as the shared Redis client for TokenGate.
- **Reason**: First-class support for Lua scripts (`EVAL`/`EVALSHA`), Redis Streams (`XADD`/`XREADGROUP`), timeouts, pooling, and context propagation, matching both Phase 1 circuit breaker and Phase 2 rate limiting/budget/telemetry plans (consistent with `docs/adr/0001-go-stdlib-first.md`).
- **Trade-off**: Introduces our first third-party Go dependency module instead of maintaining a hand-rolled RESP client.
- **Scope**: `app/backend/` Redis-backed components (circuit breaker, rate limiter, atomic budget, telemetry producer/worker).
- **Date**: 2026-12-25
- **Status**: active

### AD-002
- **Decision**: Use `github.com/jackc/pgx/v5` (`pgxpool`) with embedded SQL migrations (`//go:embed`) applied idempotently at startup via `schema_migrations`.
- **Reason**: Idiomatic, high-performance PostgreSQL driver with context propagation and pooling; embedded migrations keep local and CI startup self-contained with zero extra CLI tool (consistent with `docs/adr/0001-go-stdlib-first.md`).
- **Trade-off**: Introduces a PostgreSQL driver dependency and a minimal startup migration runner instead of an external migration binary (`goose` / `golang-migrate`).
- **Scope**: `app/backend/` PostgreSQL-backed components (virtual API keys, future tenants, dynamic routes, telemetry worker).
- **Date**: 2026-12-25
- **Status**: active

### AD-003
- **Decision**: Use official `go.opentelemetry.io/otel` SDK and OTLP HTTP/gRPC + stdout exporters encapsulated in `internal/observability`, disabled/noop by default via `OTEL_ENABLED=false`.
- **Reason**: Industry-standard W3C TraceContext propagation, vendor-neutral OTLP export, zero overhead in tests/default local runs, and race-free dependency injection for unit/integration testing (consistent with `docs/adr/0001-go-stdlib-first.md`).
- **Trade-off**: Adds official OpenTelemetry Go SDK dependencies instead of hand-rolling OTLP protobuf encoding.
- **Scope**: `app/backend/` gateway (`cmd/gateway`) and telemetry worker (`cmd/worker`).
- **Date**: 2026-12-29
- **Status**: active

## Testing

> From `AGENTS.md` and `.github/workflows/ci.yml` - confirmed by the user with tasks approval. Local Windows host has no `gcc`, so `-race` runs automatically when `gcc` is present (including Linux CI in `ci.yml`).

| Code layer | Test type | Depth | Location | Command |
| --- | --- | --- | --- | --- |
| Core packages (`fallback`, `breaker`, `provider`) | unit + race | 1:1 to criteria; state transitions, concurrency, edge cases (`miniredis/v2` for Lua/Redis) | `app/backend/internal/*/*_test.go` | `go test -race -v ./internal/...` |
| HTTP handlers (`handler`) | unit / httptest | happy, fallback, error envelopes, headers, structured log assertions | `app/backend/internal/handler/*_test.go` | `go test -race -v ./internal/handler` |
| Config (`config`) | unit | defaults, bounds, invalid formats, duplicate/security redaction | `app/backend/internal/config/*_test.go` | `go test -race -v ./internal/config` |
| Whole repo gate | format + vet + race test + build | matches `.github/workflows/ci.yml` | `app/backend/` | `gofmt -l . ; go vet ./... ; go test -race -v ./... ; go build ./...` |
| Frontend (`app/frontend/`) | unit + component + BFF | 1:1 to criteria; validation, sanitization, Web Crypto session, proxy allowlist, UI flows (`vitest` + Testing Library) | `app/frontend/src/test/*.test.tsx` | `npm --prefix app/frontend test -- --run` |

## Handoff

- **Feature**: `docs/specs/013-admin-observability-and-sandbox-api/`
- **Phase / Slice**: Complete (`S1`–`S4`, all local gates green with `-race`, committed locally awaiting PR approval)
- **Completed**: `001`, `002`, `003`, `004`, `005`, `006`, `007`, `008`, `009`, `010`, `011`, `012`, `013`
- **In-progress**: none
- **Next step**: Phase 3 — Next.js observability & management dashboard (Spec 014) and interactive Sandbox UI (Spec 015).
- **Blockers**: none
- **Uncommitted files**: none
- **Branch**: `feat/admin-observability-and-sandbox-api`
