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

## Handoff

- **Feature**: `docs/specs/012-k6-benchmark-and-concurrency-tests/`
- **Phase / Slice**: Complete (`S1`–`S3`, Phase 2 100% complete, all local checks green with `-race` and real `k6` benchmarks recorded)
- **Completed**: `001`, `002`, `003`, `004`, `005`, `006`, `007`, `008`, `009`, `010`, `011`, `012`
- **In-progress**: none
- **Next step**: Phase 3 — Product & Showcase (Next.js observability & management dashboard, interactive Sandbox mode).
- **Blockers**: none
- **Uncommitted files**: none
- **Branch**: `feat/k6-benchmark-and-concurrency-tests`
