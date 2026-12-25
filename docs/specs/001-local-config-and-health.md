# 001 - Local Infra, Config Loader, and Health Endpoint

- **Status:** Implemented
- **Phase:** Phase 1
- **Related ADR(s):** [0001](../adr/0001-go-stdlib-first.md), [0003](../adr/0003-monorepo-backend-frontend-layout.md)

## Goal

Provide the minimum runnable foundation for local development in Phase 1: PostgreSQL and Redis via Docker Compose, a sanitized `.env.example`, a stdlib-only Go configuration loader with validation, and a `GET /healthz` HTTP endpoint with graceful shutdown.

## Non-Goals

- Connecting to PostgreSQL or Redis from the Go binary (covered in subsequent Phase 1 specs).
- Database migrations or seed data.
- Authentication, virtual API keys, or `POST /v1/chat/completions`.
- Running the gateway or frontend inside Docker Compose yet.

## Contract / Interface

### 1. Local Infrastructure (`docker-compose.yml`)

- `postgres`: `postgres:16-alpine`
  - Port: `${POSTGRES_PORT:-5432}:5432`
  - Env: `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` (defaults for local dev only)
  - Volume: named volume `tokengate_pgdata`
  - Healthcheck: `pg_isready -U ${POSTGRES_USER:-tokengate} -d ${POSTGRES_DB:-tokengate}`
- `redis`: `redis:7-alpine`
  - Port: `${REDIS_PORT:-6379}:6379`
  - Volume: named volume `tokengate_redisdata`
  - Healthcheck: `redis-cli ping`

### 2. Environment Variables (`.env.example` and `app/backend/internal/config`)

| Variable | Required | Default | Validation |
| --- | --- | --- | --- |
| `PORT` | No | `8080` | Integer between `1` and `65535` |
| `LOG_LEVEL` | No | `info` | One of `debug`, `info`, `warn`, `error` (case-insensitive) |
| `SHUTDOWN_TIMEOUT` | No | `10s` | Valid positive Go duration (`time.ParseDuration`, `> 0`) |
| `DATABASE_URL` | Yes | - | Non-empty string with `postgres://` or `postgresql://` prefix |
| `REDIS_URL` | Yes | - | Non-empty string with `redis://` or `rediss://` prefix |

`config.Load()` reads from the process environment via a helper accepting a lookup function (`func(string) (string, bool)`) so unit tests never mutate global env state.

### 3. HTTP Server & Health Endpoint (`app/backend/cmd/gateway`)

- Uses `net/http` `http.NewServeMux()` and structured JSON logging via `log/slog`.
- Route: `GET /healthz`
  - Status: `200 OK`
  - Header: `Content-Type: application/json`
  - Body: `{"status":"ok"}`
- Server timeouts configured explicitly: `ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `WriteTimeout: 15s`, `IdleTimeout: 60s`.
- Graceful shutdown on `SIGINT` / `SIGTERM` using `signal.NotifyContext` and `server.Shutdown(ctx)` bounded by `SHUTDOWN_TIMEOUT`.

## Edge Cases & Error Handling

- Missing `DATABASE_URL` or `REDIS_URL` -> `config.Load()` returns a descriptive error naming the missing variable; `main` logs the error and exits non-zero.
- Invalid `PORT` (non-numeric, `<= 0`, or `> 65535`) -> `config.Load()` returns an error.
- Invalid `LOG_LEVEL` -> `config.Load()` returns an error listing allowed values.
- Invalid or non-positive `SHUTDOWN_TIMEOUT` (e.g., `abc`, `0s`, `-5s`) -> `config.Load()` returns an error.
- Wrong URL scheme for `DATABASE_URL` or `REDIS_URL` -> `config.Load()` returns an error.
- Unsupported HTTP method on `/healthz` (e.g., `POST /healthz`) -> `405 Method Not Allowed` (handled natively by Go's `ServeMux` pattern `GET /healthz`).
- Shutdown signal received while a request is in flight -> server stops accepting new connections and waits up to `SHUTDOWN_TIMEOUT` before returning.

## Acceptance Criteria

- [x] `docker-compose.yml` defines `postgres` and `redis` with named volumes and healthchecks.
- [x] `.env.example` documents all config variables with sanitized local defaults (no real secrets).
- [x] `config.LoadFrom(lookup)` validates all defaults, missing required variables, invalid port, invalid log level, invalid shutdown timeout, and invalid URL schemes.
- [x] Unit tests in `app/backend/internal/config/config_test.go` cover happy path and every edge case above.
- [x] `GET /healthz` returns `200 OK` with `{"status":"ok"}` and `Content-Type: application/json`; `POST /healthz` returns `405 Method Not Allowed`.
- [x] Handler test verifies `GET /healthz` and `POST /healthz` using `net/http/httptest`.
- [x] `main.go` uses `log/slog` (JSON), configures HTTP server timeouts, and shuts down gracefully on `SIGINT`/`SIGTERM`.
- [x] `gofmt -l .`, `go vet ./...`, `go test ./...`, and `go build ./...` pass inside `app/backend/`.
