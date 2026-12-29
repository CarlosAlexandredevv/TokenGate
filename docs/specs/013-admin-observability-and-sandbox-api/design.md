# Admin Observability & Sandbox API Design

## Architecture Overview

Spec 013 extends `app/backend/` following `docs/adr/0001-go-stdlib-first.md` with zero new external Go dependencies:

1. **Migration `006_add_observability_indexes.sql`** (`internal/store/migrations/`):
   - Adds idempotent B-tree indexes on `telemetry_events` for `provider`, `status_code`, `request_id`, and non-empty `pii_action` to accelerate `/admin/logs` and `/admin/metrics/overview`.
2. **Package `internal/analytics`**:
   - `types.go`: Strongly typed query/result models (`OverviewQuery`, `OverviewResult`, `BudgetSummary`, `LogsQuery`, `LogsPage`, `LogEntry`) and strict validation/normalization helpers (window presets, custom RFC3339 ranges capped at 90 days, deterministic bucket intervals `1h`/`6h`/`1d`, status/status-class parsing).
   - `postgres.go`: `PostgresReader` implementing `Reader` using `pgxpool.Pool` against `telemetry_events`, `api_keys`, and `budget_usage`. Uses parameterized SQL only (never string-interpolating user values), `PERCENTILE_CONT(0.50/0.95)` for latency percentiles, and `date_bin` for timeseries buckets.
   - `memory.go`: `MemoryReader` implementing `Reader` over in-memory `telemetry.Event` and budget records for deterministic unit/handler testing.
3. **Circuit Breaker Inspection (`internal/breaker`)**:
   - Adds read-only `Snapshot` struct, `Inspector` interface, and `(*RedisBreaker).Inspect(ctx, provider)` using `HGETALL` + effective state computation at current clock time (never mutating Redis keys).
   - Adds thread-safe `MemoryBreaker` implementing both `Breaker` and `Inspector` (plus `Reset()`) for isolated Sandbox execution.
4. **Configuration (`internal/config`)**:
   - `CORS_ALLOWED_ORIGINS` (default empty): validated comma-separated list of `*` or `http(s)://host[:port]` origins.
   - `SANDBOX_ENABLED` (default `false`), `SANDBOX_RATE_LIMIT_IP_RPM` (default `20`), `SANDBOX_RATE_LIMIT_GLOBAL_RPM` (default `120`), `SANDBOX_MAX_INJECTED_LATENCY` (default `2000ms`, max `5000ms`).
5. **HTTP Handlers & Middleware (`internal/handler`)**:
   - `admin_observability.go`: `GET /admin/metrics/overview`, `GET /admin/logs`, `GET /admin/routes` wired behind `requireAdminKey`.
   - `sandbox.go`: `POST /sandbox/chat/completions` with `SandboxConfig`, `SandboxRateLimiter` (Redis Lua fixed-window RPM counter with thread-safe in-memory fallback), isolated `MemoryBreaker`, Mock-only `fallback.Executor`, real `pii.Apply`, and JSON + SSE streaming responses.
   - `cors.go`: `WithCORS(allowedOrigins []string, next http.Handler) http.Handler`.
   - `health.go`: Adds `WithAnalyticsReader`, `WithRouteCatalog`, `WithSandbox`, `WithCORSAllowedOrigins` options and `NewHandler(...) http.Handler` (keeping `NewMux(...) *http.ServeMux` backward-compatible).
