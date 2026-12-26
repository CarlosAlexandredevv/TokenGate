# Virtual API Keys Tasks

**Approved**: 2026-12-26 - user: "Sim"
**Slice gate**: `cd app/backend && (command -v gcc >/dev/null 2>&1 && go test -race -v ./internal/config ./internal/store ./internal/apikey ./internal/handler || go test -v ./internal/config ./internal/store ./internal/apikey ./internal/handler)`
**Run all**: `cd app/backend && (command -v gcc >/dev/null 2>&1 && go test -race -v ./internal/config ./internal/store ./internal/apikey ./internal/handler || go test -v ./internal/config ./internal/store ./internal/apikey ./internal/handler)`
**Build**: `cd app/backend && test -z "$(gofmt -l .)" && go vet ./... && (command -v gcc >/dev/null 2>&1 && go test -race -v ./... || go test -v ./...) && go build ./...`

## Slices

- [x] **S1** `ADMIN_API_KEY` config, `internal/store` (`pgxpool` `Open` + advisory-locked embedded `Migrate` + `001_create_api_keys.sql`), `internal/apikey` core + `PostgresStore`, `handler.NewMux` with fail-closed `requireAPIKey` on `POST /v1/chat/completions` and public `GET /healthz`, plus `cmd/gateway/main.go` wiring and `.env.example` - CFG-01, AUTH-01, AUTH-02, AUTH-06
  Where: `app/backend/go.mod`, `app/backend/go.sum`, `app/backend/internal/config/config.go`, `app/backend/internal/config/config_test.go`, `app/backend/internal/store/postgres.go`, `app/backend/internal/store/migrate.go`, `app/backend/internal/store/migrations/001_create_api_keys.sql`, `app/backend/internal/store/store_test.go`, `app/backend/internal/apikey/apikey.go`, `app/backend/internal/apikey/postgres.go`, `app/backend/internal/apikey/apikey_test.go`, `app/backend/internal/handler/auth.go`, `app/backend/internal/handler/health.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/chat_test.go`, `app/backend/internal/handler/health_test.go`, `app/backend/cmd/gateway/main.go`, `.env.example`
- [x] **S2** Revocation/expiry checks (`status == "revoked"`, `expires_at <= now` with deterministic `WithClock`), `allowed_models` scoping (`403 model_not_allowed` + fail-closed missing context record guard), and fail-closed DB failure (`503 auth_unavailable`) on `POST /v1/chat/completions` - AUTH-03, AUTH-04, AUTH-05
  Where: `app/backend/internal/handler/auth.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/health.go`, `app/backend/internal/handler/auth_test.go`
- [x] **S3** Admin authentication (`requireAdminKey` using constant-time match) and key provisioning (`POST /admin/keys`, shared `decodeStrictJSON` preserving `invalid_json` on chat and `invalid_request` on admin, `KEY-02` length/count bounds, `expires_at` strict `RFC3339`, `1 MiB` body limit) - ADM-01, ADM-02, KEY-01, KEY-02, KEY-08
  Where: `app/backend/internal/handler/admin.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/health.go`, `app/backend/internal/handler/admin_test.go`
- [x] **S4** Admin key listing (`GET /admin/keys` with optional `?tenant_id=`, `created_at DESC`, omitting secrets), atomic idempotent revocation (`POST /admin/keys/{id}/revoke`), DB outage mapping (`503 storage_unavailable`), and structured `slog` observability without secret leakage - KEY-03, KEY-04, KEY-05, KEY-06, KEY-07, OBS-01
  Where: `app/backend/internal/handler/admin.go`, `app/backend/internal/handler/admin_test.go`, `app/backend/internal/handler/auth.go`, `app/backend/internal/handler/chat.go`, `app/backend/internal/handler/auth_test.go`

## Handoff

**Settled mid-build:** none
**Dispatched:** Verifier at `61fb52c9ab9a3c31db6bf3f40b5c269e3a06d6d2` (returned: FAIL, 1 finding)
**Walked:** none
