# Virtual API Keys Design

**Spec**: `docs/specs/004-virtual-api-keys/spec.md`
**Status**: Draft
**Reviewed**: review.md

---

## Architecture Overview

Virtual API Keys adds the first PostgreSQL persistence layer (`store`), a domain/repository package (`apikey`), fail-closed Bearer authentication middleware on `POST /v1/chat/completions`, and `ADMIN_API_KEY`-protected CRUD endpoints (`/admin/keys*`). Startup opens a `pgxpool`, applies embedded SQL migrations inside transactions before binding the HTTP server, and fails fast if `ADMIN_API_KEY` is missing or PostgreSQL/migrations fail.

```mermaid
sequenceDiagram
    participant C as Client
    participant MW as requireAPIKey
    participant H as handleChatCompletions
    participant DB as PostgreSQL (api_keys)
    participant E as fallback.Executor

    C->>MW: POST /v1/chat/completions (Bearer sk-gw-...)
    MW->>MW: parseBearerToken + SHA-256 hash
    alt Missing / malformed Bearer
        MW-->>C: 401 invalid_api_key
    else Valid format
        MW->>DB: SELECT ... FROM api_keys WHERE key_hash = $1
        alt DB error / timeout
            MW-->>C: 503 auth_unavailable (fail-closed)
        else Not found
            MW-->>C: 401 invalid_api_key
        else revoked / expired
            MW-->>C: 401 api_key_revoked / api_key_expired
        else Active
            MW->>H: Forward with apikey.Record in context
            H->>H: decodeStrictJSON + validateChatRequest
            H->>H: apikey.AllowsModel(rec.AllowedModels, req.Model)
            alt Model disallowed
                H-->>C: 403 model_not_allowed
            else Model allowed
                H->>E: Execute(ctx, req)
                E-->>H: Result / Error
                H-->>C: Response + log(tenant_id, key_id, key_prefix)
            end
        end
    end
```

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| `config.LoadFrom` | `app/backend/internal/config/config.go` | Follow existing required-env parsing pattern for `ADMIN_API_KEY` without logging secrets. |
| `writeJSON` / `writeError` | `app/backend/internal/handler/chat.go` | Reuse OpenAI-compatible JSON error envelope across auth middleware and admin handlers. |
| `resolveRequestID` | `app/backend/internal/handler/chat.go` | Reuse for `X-Request-Id` on both chat and admin requests. |
| `decodeChatRequest` pattern | `app/backend/internal/handler/chat.go` | Extract shared `decodeStrictJSON(w, r, dst)` enforcing `maxRequestBodyBytes` (`1 MiB`) and rejecting trailing JSON tokens. |
| `fallback.Executor` | `app/backend/internal/fallback/executor.go` | Unchanged; invoked only after auth, body validation, and `allowed_models` succeed. |

### Integration Points

| System | Integration Method |
| --- | --- |
| Gateway startup | `cmd/gateway/main.go` validates `cfg.AdminAPIKey`, calls `store.Open` and `store.Migrate` with bounded context, and passes `apikey.NewPostgresStore(pool)` + `cfg.AdminAPIKey` to `handler.NewMux`. |
| HTTP routing | `handler.NewMux` replaces unauthenticated wiring so `POST /v1/chat/completions` cannot be mounted without `apikey.Store` and `/admin/keys*` cannot be mounted without `ADMIN_API_KEY`. |
| PostgreSQL | `pgxpool.Pool` using `DATABASE_URL` already present in `config.Config` (`app/backend/internal/config/config.go:37,75`) and `.env.example:11`. |
| Local env template | `.env.example` documents `ADMIN_API_KEY=change-me-admin-key`. |

---

## Components

### Config (`internal/config`)

- **Purpose**: Parse and validate required `ADMIN_API_KEY` at startup (`CFG-01`).
- **Location**: `app/backend/internal/config/config.go`
- **Changes**:
  - Add `AdminAPIKey string` field to `Config`.
  - Add `parseRequiredSecret(lookup, "ADMIN_API_KEY")` trimming whitespace and returning `"missing required environment variable ADMIN_API_KEY"` when absent/blank (never echoing the value).
- **Reuses**: `config.LoadFrom` convention.

### PostgreSQL Pool & Embedded Migrations (`internal/store`)

- **Purpose**: Open a bounded `pgxpool.Pool` and apply versioned embedded SQL migrations idempotently at startup (`CFG-01`).
- **Location**: `app/backend/internal/store/postgres.go`, `app/backend/internal/store/migrate.go`, `app/backend/internal/store/migrations/001_create_api_keys.sql`
- **Interfaces**:
  - `Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error)` - parses config via `pgxpool.ParseConfig`, sets `cfg.ConnConfig.ConnectTimeout = 2 * time.Second`, creates pool with `pgxpool.NewWithConfig`, pings DB with a bounded context (closing the pool if `Ping` fails), and returns redacted errors on failure (never containing raw `databaseURL`).
  - `Migrate(ctx context.Context, pool *pgxpool.Pool) error` - acquires a dedicated pooled connection (`pool.Acquire`), takes a session-level `pg_advisory_lock` with a fixed constant `int64` key (released via `defer pg_advisory_unlock` before releasing the conn), runs `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`, sorts embedded `*.sql` files lexicographically by filename, and applies each unapplied file inside its own transaction (`BEGIN` -> execute SQL -> `INSERT INTO schema_migrations (version) VALUES ($1)` -> `COMMIT`, rolling back on error).
  - `Ping` error handling wraps failures without embedding credentials.
- **Dependencies**: `github.com/jackc/pgx/v5/pgxpool`, `embed`, `io/fs`, `sort`.

### Virtual API Key Domain & Store (`internal/apikey`)

- **Purpose**: Key generation, SHA-256 hashing, constant-time admin secret matching, model scope rules, and PostgreSQL persistence (`KEY-01`..`KEY-07`, `AUTH-02`..`AUTH-05`).
- **Location**: `app/backend/internal/apikey/apikey.go`, `app/backend/internal/apikey/postgres.go`
- **Interfaces**:
  - `Generate() (plaintext, prefix, hash string, err error)` - `sk-gw-` + 32 `crypto/rand` bytes encoded with `base64.RawURLEncoding` (49 chars total); `prefix = plaintext[:12]`; `hash = Hash(plaintext)`.
  - `GenerateID() (string, error)` - 16 `crypto/rand` bytes hex-encoded (32 lowercase hex chars).
  - `Hash(plaintext string) string` - lowercase hex SHA-256 digest.
  - `NormalizeAllowedModels(models []string) ([]string, error)` - trims entries, enforces `len(models) <= 100`, rejects blank/whitespace-only or `> 128`-byte items, deduplicates preserving first-seen order; returns empty non-nil slice `[]string{}` when input is nil/empty.
  - `AllowsModel(allowed []string, model string) bool` - returns `true` when `len(allowed) == 0`, when `"*"` is in `allowed`, or when trimmed `model` exactly matches an element (case-sensitive).
  - `ConstantTimeMatch(provided, expected string) bool` - returns `false` if either string is empty, otherwise `subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1`.
  - `Store` interface:
    - `Create(ctx context.Context, rec Record) (Record, error)`
    - `GetByHash(ctx context.Context, hash string) (Record, error)`
    - `List(ctx context.Context, tenantID string) ([]Record, error)`
    - `Revoke(ctx context.Context, id string, now time.Time) (Record, error)`
  - `NewPostgresStore(pool *pgxpool.Pool) *PostgresStore` (default query timeout `2 * time.Second`; sentinel errors `ErrNotFound`, `ErrAlreadyExists`).
- **Dependencies**: `crypto/rand`, `crypto/sha256`, `crypto/subtle`, `encoding/base64`, `encoding/hex`, `github.com/jackc/pgx/v5`, `github.com/jackc/pgx/v5/pgconn`, `github.com/jackc/pgx/v5/pgxpool`.

### HTTP Middleware & Admin Handlers (`internal/handler`)

- **Purpose**: Enforce Bearer API key auth and model scoping on `/v1/chat/completions`, serve protected `/admin/keys*` routes, keep `/healthz` public, and emit safe structured logs (`ADM-01`..`ADM-02`, `AUTH-01`..`AUTH-06`, `KEY-01`..`KEY-08`, `OBS-01`).
- **Location**: `app/backend/internal/handler/health.go`, `app/backend/internal/handler/auth.go`, `app/backend/internal/handler/admin.go`, `app/backend/internal/handler/chat.go`
- **Interfaces**:
  - `type Option func(*muxConfig)` and `func WithClock(clock func() time.Time) Option` (defaults to `time.Now` when omitted; used for deterministic `expires_at` checks in tests).
  - `NewMux(exec *fallback.Executor, keys apikey.Store, adminAPIKey string, opts ...Option) *http.ServeMux` - mounts:
    - `GET /healthz` (public)
    - `POST /v1/chat/completions` (`requireAPIKey(keys, clock, handleChatCompletions(exec))`)
    - `POST /admin/keys` (`requireAdminKey(adminAPIKey, handleCreateAPIKey(keys, clock))`)
    - `GET /admin/keys` (`requireAdminKey(adminAPIKey, handleListAPIKeys(keys))`)
    - `POST /admin/keys/{id}/revoke` (`requireAdminKey(adminAPIKey, handleRevokeAPIKey(keys, clock))`)
  - Context key (unexported struct) stores authenticated `apikey.Record` for `handleChatCompletions`.
  - `parseBearerToken(header string) (string, bool)` - splits on whitespace, requires 2 parts, `strings.EqualFold(parts[0], "Bearer")`, non-empty `parts[1]`, no extra segments.
  - `decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) error` - wraps `r.Body` with `http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)` and rejects trailing JSON tokens.

---

## Data Models

### SQL Schema (`001_create_api_keys.sql`)

```sql
CREATE TABLE IF NOT EXISTS api_keys (
    id             TEXT PRIMARY KEY,
    tenant_id      TEXT NOT NULL,
    name           TEXT NOT NULL,
    key_prefix     TEXT NOT NULL,
    key_hash       TEXT NOT NULL UNIQUE,
    allowed_models TEXT[] NOT NULL DEFAULT '{}',
    status         TEXT NOT NULL CHECK (status IN ('active', 'revoked')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at     TIMESTAMPTZ,
    expires_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS api_keys_tenant_id_created_at_idx
    ON api_keys (tenant_id, created_at DESC);

CREATE INDEX IF NOT EXISTS api_keys_created_at_idx
    ON api_keys (created_at DESC);
```

### Go Types (`internal/apikey`)

```go
type Record struct {
    ID            string     `json:"id"`
    TenantID      string     `json:"tenant_id"`
    Name          string     `json:"name"`
    KeyPrefix     string     `json:"key_prefix"`
    KeyHash       string     `json:"-"`
    AllowedModels []string   `json:"allowed_models"`
    Status        string     `json:"status"`
    CreatedAt     time.Time  `json:"created_at"`
    RevokedAt     *time.Time `json:"revoked_at"`
    ExpiresAt     *time.Time `json:"expires_at"`
}

type createAPIKeyRequest struct {
    TenantID      string   `json:"tenant_id"`
    Name          string   `json:"name"`
    AllowedModels []string `json:"allowed_models"`
    ExpiresAt     *string  `json:"expires_at"`
}

type CreateResponse struct {
    Record
    APIKey string `json:"api_key"`
}

type ListResponse struct {
    Data []Record `json:"data"`
}
```

`createAPIKeyRequest` lives in `internal/handler/admin.go`. `TenantID` and `Name` are trimmed and validated as non-empty and `<= 128` bytes. `ExpiresAt == nil` means no expiry; a non-nil pointer must be non-empty, parse strictly with `time.RFC3339`, and satisfy `parsed.After(now)`.

### SQL Operations

- **Create**: `INSERT INTO api_keys (id, tenant_id, name, key_prefix, key_hash, allowed_models, status, created_at, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING ...` (maps SQLSTATE `23505` to `ErrAlreadyExists`).
- **GetByHash**: `SELECT id, tenant_id, name, key_prefix, key_hash, allowed_models, status, created_at, revoked_at, expires_at FROM api_keys WHERE key_hash = $1` (maps `pgx.ErrNoRows` to `ErrNotFound`).
- **List**: optional `WHERE tenant_id = $1`, always `ORDER BY created_at DESC`; initializes empty `[]Record{}` so JSON encodes `"data": []`.
- **Revoke**: `UPDATE api_keys SET status = 'revoked', revoked_at = COALESCE(revoked_at, $2) WHERE id = $1 RETURNING ...` (single atomic statement; idempotent because `COALESCE` preserves the initial `revoked_at`; maps `pgx.ErrNoRows` to `ErrNotFound`).

---

## Error Handling

Order of checks matters to avoid leaking data or doing wasted work:

1. **Admin routes (`/admin/keys*`)**:
   - Set `X-Request-Id` first.
   - `requireAdminKey` runs before reading the body or touching PostgreSQL (`ADM-01`).
   - `POST /admin/keys` decodes strictly via `decodeStrictJSON` (`413 request_too_large` over `1 MiB`; non-`MaxBytesError` decode errors map to `400 invalid_request`), trims/validates `tenant_id`, `name`, `allowed_models` (bounds per `KEY-02`), and `expires_at` (`*string`, non-empty RFC3339, must be `> now`), generates key material, and inserts into PostgreSQL. `ErrAlreadyExists` maps to `500 server_error / internal_error` without returning the key; any other store error maps to `503 server_error / storage_unavailable`.
   - `POST /admin/keys/{id}/revoke` rejects blank `id` with `400 invalid_request`; maps `ErrNotFound` to `404 api_key_not_found`; maps other store errors to `503 storage_unavailable`.
2. **Chat route (`POST /v1/chat/completions`)**:
   - Set `X-Request-Id` first.
   - `requireAPIKey` parses Bearer header (`401 invalid_api_key`), hashes with SHA-256, calls `keys.GetByHash` (any error except `ErrNotFound` -> `503 auth_unavailable`; `ErrNotFound` -> `401 invalid_api_key`), checks `status == "revoked"` (`401 api_key_revoked`), then checks `expires_at != nil && !now.Before(*expires_at)` (`401 api_key_expired`). Note: if a key is both revoked and expired, `revoked` takes precedence.
   - `handleChatCompletions` checks `rec, ok := apiKeyFromContext(r.Context())` and fails closed (`401 authentication_error / invalid_api_key` without calling `exec.Execute`) if `!ok`. It then reads/decodes JSON via `decodeStrictJSON` (`413 request_too_large` over `1 MiB`; non-`MaxBytesError` decode errors map to `400 invalid_json`, preserving existing behavior), validates chat request (`400 invalid_request`), checks `apikey.AllowsModel(rec.AllowedModels, req.Model)` (`403 model_not_allowed`), and only then invokes `exec.Execute`.
   - Every response log on an authenticated chat request includes `tenant_id`, `key_id`, and `key_prefix` (`OBS-01`).

---

## Must never

| # | Mechanism |
| --- | --- |
| N1 | `apikey.PostgresStore` accepts and stores only `key_hash` (never plaintext); `Record.KeyHash` has `json:"-"`; `CreateResponse` is constructed only inside `handleCreateAPIKey`; logs emit only `key_id` and `key_prefix` (never `Authorization` header, plaintext key, `key_hash`, or `ADMIN_API_KEY`). |
| N2 | `handler.NewMux` unconditionally wraps `POST /v1/chat/completions` in `requireAPIKey`; `requireAPIKey` returns `401`/`503` without calling `next` (so `exec.Execute` is never reached). |
| N3 | `handleChatCompletions` requires `rec, ok := apiKeyFromContext(r.Context())` (failing closed with `401` when `!ok`) and checks `apikey.AllowsModel(rec.AllowedModels, req.Model)` immediately after `validateChatRequest` and before `exec.Execute`, returning `403 model_not_allowed` on mismatch. |
| N4 | `requireAPIKey` maps every non-`ErrNotFound` error from `keys.GetByHash` (including timeouts and connection errors) to `503 auth_unavailable` without calling `next`. |
| N5 | `handler.NewMux` unconditionally wraps all three `/admin/keys*` routes in `requireAdminKey`, which enforces `apikey.ConstantTimeMatch` against non-empty startup-validated `cfg.AdminAPIKey`. |

---

## Risks & Concerns

| Concern | Location (file:line) | Impact | Mitigation |
| --- | --- | --- | --- |
| Existing `handler` tests call removed unauthenticated `NewMux(provider)` / `NewMuxWithExecutor(exec)` | `app/backend/internal/handler/chat_test.go:25`, `health_test.go` | Compilation fails until tests supply a test `apikey.Store` and `adminAPIKey` | Update test setup helpers in the same slice while keeping every existing assertion intact (no deleted/weakened assertions). |
| CI runs `go test -race -v ./...` with no PostgreSQL service container | `.github/workflows/ci.yml:41-42` | Integration tests requiring a live DB would fail or skip in CI | Prove all spec criteria via deterministic unit/`httptest` tests with an in-memory `apikey.Store` test double; add real-PG test gated on `TEST_DATABASE_URL` as an extra verification when Postgres is available. |
| `pgxpool` connection errors can leak URLs/passwords if formatted raw | `app/backend/internal/store/postgres.go` | Credentials could appear in startup stderr JSON logs | Return fixed redacted error messages (never `%w` wrapping raw `databaseURL` from `ParseConfig` failure), matching `config.parseRequiredURL` convention. |
| Raw `ADMIN_API_KEY` or `Authorization` header logged by middleware | `app/backend/internal/handler/auth.go`, `admin.go` | Secret exposure in structured logs | Never pass header values or token strings into `slog` attributes. |
| Hung PostgreSQL query stalls request until HTTP `WriteTimeout` | `app/backend/internal/apikey/postgres.go` | Exhausted goroutines and slow `503` fail-closed responses | Wrap each `PostgresStore` query in `context.WithTimeout(ctx, s.timeout)` (`2s` default). |

---

## Tech Decisions (only non-obvious ones)

| Decision | Choice | Rationale |
| --- | --- | --- |
| Key ID format | 16 random bytes hex (32 chars) via `crypto/rand` | Zero extra UUID dependency; matches `resolveRequestID` convention in `handler/chat.go`. |
| List response envelope | `{"data": [...]}` | Matches OpenAI REST API list convention and keeps top-level JSON an object. |
| Migration execution | Embedded SQL (`//go:embed`) run transactionally at startup | Recorded project-wide in `docs/specs/STATE.md` as `AD-002`. |
| No production `MemoryStore` | Test double lives in `handler` test files only | Avoids shipping dead in-memory store code in production packages. |
| Revoke idempotency | Single `UPDATE ... SET status = 'revoked', revoked_at = COALESCE(revoked_at, $2) WHERE id = $1 RETURNING ...` | Atomic across concurrent revokes and preserves original `revoked_at` in one round trip. |
