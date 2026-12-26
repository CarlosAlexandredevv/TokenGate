# Rate Limiting (RPM/TPM) Design

**Spec**: `docs/specs/006-rate-limiting/spec.md`
**Status**: Approved
**Reviewed**: review.md

---

## Architecture Overview

Per-API-key RPM and TPM rate limiting is implemented as a dedicated `internal/ratelimit` package backed by Redis Lua scripts (conforming to `AD-001`) and wired into `handleChatCompletions` via an optional `handler.WithRateLimiter` mux option. Per-key overrides live in nullable `rpm_limit` / `tpm_limit` columns on `api_keys` added via embedded SQL migration `002_add_api_key_rate_limits.sql` (conforming to `AD-002`), with global defaults loaded in `internal/config`.

Rate limiting runs inside `handleChatCompletions` strictly **after** `requireAPIKey`, `decodeChatRequest`, `validateChatRequest`, and `apikey.AllowsModel`, and strictly **before** `exec.Execute`. This guarantees pre-flight rejections never consume quota (`RL-09`), blocked requests never touch fallback/breaker/providers (`RL-08`), and multi-provider fallback chains consume RPM only once (`RL-10`).

```mermaid
sequenceDiagram
    participant C as Client
    participant A as requireAPIKey
    participant H as handleChatCompletions
    participant RL as ratelimit.RedisLimiter
    participant R as Redis (Lua)
    participant E as fallback.Executor

    C->>A: POST /v1/chat/completions (Bearer sk-gw-...)
    A->>H: Authenticated apikey.Record (with RPMLimit/TPMLimit)
    H->>H: Decode & validate JSON, check AllowsModel
    H->>H: Resolve EffectiveLimits & EstimatePromptTokens
    H->>RL: Allow(ctx, key.ID, limits, estTokens)
    RL->>R: EVALSHA allowScript (KEYS=[rl:{key_id}], TIME window)
    alt Redis error (fail-open)
        R-->>RL: error
        RL-->>H: Decision{Allowed: true, FailOpen: true}
        H->>E: Execute(ctx, req)
        E-->>H: response
        H-->>C: HTTP response (no X-RateLimit-* headers)
    else Limit exceeded
        R-->>RL: {0, "rpm"|"tpm", window, remRPM, remTPM, resetSec}
        RL-->>H: Decision{Allowed: false, ...}
        H-->>C: 429 rate_limit_exceeded + Retry-After + X-RateLimit-*
    else Allowed (RPM+1 and TPM+est reserved)
        R-->>RL: {1, "", window, remRPM, remTPM, resetSec}
        RL-->>H: Decision{Allowed: true, WindowID, ReservedTokens, ...}
        H->>E: Execute(ctx, req)
        alt Upstream succeeded
            E-->>H: ChatResponse (usage.total_tokens)
            H->>RL: Reconcile(withoutCancelCtx, key.ID, window, actual-est, limitTPM)
            RL->>R: EVALSHA reconcileScript (clamp >= 0, skip if expired)
            H-->>C: 200 OK + X-RateLimit-* headers
        else Upstream failed
            E-->>H: error
            H->>RL: Reconcile(withoutCancelCtx, key.ID, window, -est, limitTPM)
            RL->>R: EVALSHA reconcileScript (refund TPM, keep RPM)
            H-->>C: Upstream error + X-RateLimit-* headers
        end
    end
```

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| `parsePositiveInt` | `app/backend/internal/config/config.go:237` | Parse and validate `DEFAULT_RPM_LIMIT` and `DEFAULT_TPM_LIMIT` (`RL-01`). |
| `luaNowMs` + `redis.NewScript` + `miniredis/v2` pattern | `app/backend/internal/breaker/breaker.go:88` | Reuse Redis server `TIME` with optional injectable test `Clock`, `redis.Scripter` interface, and fail-open error logging. |
| Embedded SQL migrations (`//go:embed`) | `app/backend/internal/store/migrate.go:13` | Drop `002_add_api_key_rate_limits.sql` into `migrations/`; `Migrate` applies it idempotently in sorted order (`RL-02`). |
| `apikey.Record` & `PostgresStore` | `app/backend/internal/apikey/apikey.go`, `postgres.go` | Extend `Record` with `RPMLimit *int` and `TPMLimit *int` and update `Create`/`GetByHash`/`List`/`Revoke`/`scanRecord` (`RL-03`). |
| `handler.Option` pattern (`WithClock`) | `app/backend/internal/handler/health.go:15` | Add `WithRateLimiter(limiter ratelimit.Limiter, defaults ratelimit.Limits)` so existing mux tests stay compatible. |
| `writeError` / `logChatRequest` | `app/backend/internal/handler/chat.go:196` | Reuse OpenAI-compatible error envelope and structured `slog` fields without logging plaintext keys or prompts. |

### Integration Points

| System | Integration Method |
| --- | --- |
| PostgreSQL (`api_keys` table) | `002_add_api_key_rate_limits.sql` adds nullable `rpm_limit` and `tpm_limit` `INTEGER` columns with `CHECK` constraints. |
| Redis (`*redis.Client` in `main.go`) | Shared `rdb` instance already initialized in `cmd/gateway/main.go:65` passed to `ratelimit.NewRedisLimiter(rdb, ...)`. |
| HTTP Mux (`handler.NewMux`) | Wired via `handler.WithRateLimiter(rl, ratelimit.Limits{RPM: cfg.DefaultRPMLimit, TPM: cfg.DefaultTPMLimit})` in `cmd/gateway/main.go:89`. |

---

## Components

### 1. Config Extension (`internal/config`)

- **Purpose**: Parse and validate `DEFAULT_RPM_LIMIT` (default `60`) and `DEFAULT_TPM_LIMIT` (default `100000`) (`RL-01`).
- **Location**: `app/backend/internal/config/config.go`
- **Interfaces**:
  - `Config.DefaultRPMLimit int`
  - `Config.DefaultTPMLimit int`
- **Dependencies**: None beyond existing `config.go` helpers.
- **Reuses**: `parsePositiveInt`.

### 2. API Key Persistence & Admin API (`internal/store`, `internal/apikey`, `internal/handler/admin.go`)

- **Purpose**: Persist optional per-key `rpm_limit` / `tpm_limit` overrides in PostgreSQL and expose them in Admin API endpoints (`RL-02`, `RL-03`, `RL-04`).
- **Location**:
  - `app/backend/internal/store/migrations/002_add_api_key_rate_limits.sql`
  - `app/backend/internal/apikey/apikey.go`
  - `app/backend/internal/apikey/postgres.go`
  - `app/backend/internal/handler/admin.go`
- **Interfaces**:
  - `apikey.Record` adds `RPMLimit *int` (`json:"rpm_limit"`) and `TPMLimit *int` (`json:"tpm_limit"`).
  - `createAPIKeyRequest` adds `RPMLimit *int` (`json:"rpm_limit"`) and `TPMLimit *int` (`json:"tpm_limit"`), rejecting non-nil values `<= 0` or `> math.MaxInt32` (`2147483647`) with `400 invalid_request`.
- **Dependencies**: `pgx/v5`, `internal/store`.
- **Reuses**: `store.Migrate`, `decodeStrictJSON`, `writeError`, `writeJSON`.

### 3. Rate Limiter Package (`internal/ratelimit`)

- **Purpose**: Provide effective limit resolution, deterministic prompt token estimation, and atomic Redis Lua RPM/TPM admission and TPM reconciliation/refund (`RL-05`, `RL-06`, `RL-07`, `RL-11`, `RL-12`, `RL-13`, `RL-14`, `RL-15`).
- **Location**: `app/backend/internal/ratelimit/limiter.go`
- **Interfaces**:
  - `type Limits struct { RPM int; TPM int }`
  - `type Config struct { KeyTTL time.Duration; Clock func() time.Time }` (default `KeyTTL = 120 * time.Second`; `Clock == nil` uses Redis `TIME`)
  - `type Decision struct { Allowed bool; FailOpen bool; LimitedBy string; WindowID int64; ReservedTokens int; LimitRPM int; RemainingRPM int; LimitTPM int; RemainingTPM int; ResetSeconds int }`
  - `type Limiter interface`:
    - `Allow(ctx context.Context, keyID string, limits Limits, estimatedTokens int) (Decision, error)`
    - `Reconcile(ctx context.Context, keyID string, windowID int64, deltaTokens int, limitTPM int) (remainingTPM int, ok bool, err error)`
  - `func EffectiveLimits(keyRPM, keyTPM *int, defaults Limits) Limits`
  - `func EstimatePromptTokens(messages []provider.Message) int`
  - `func NewRedisLimiter(client redis.Scripter, cfg Config) (*RedisLimiter, error)`
- **Dependencies**: `github.com/redis/go-redis/v9`, `internal/provider`.
- **Reuses**: Redis Lua `TIME` pattern and `redis.Scripter` abstraction from `internal/breaker`.

### 4. Chat Handler & Gateway Wiring (`internal/handler/chat.go`, `internal/handler/health.go`, `cmd/gateway/main.go`)

- **Purpose**: Enforce rate limits on `POST /v1/chat/completions`, write OpenAI-style `X-RateLimit-*` and `Retry-After` headers, reconcile or refund TPM after upstream completion/failure, and log rejections/errors safely (`RL-08`, `RL-09`, `RL-10`, `RL-12`, `RL-13`, `RL-14`, `RL-15`, `RL-16`).
- **Location**:
  - `app/backend/internal/handler/health.go` (`WithRateLimiter` option)
  - `app/backend/internal/handler/chat.go` (rate limit evaluation, header helper, post-response reconcile/refund, structured warning log)
  - `app/backend/cmd/gateway/main.go` (construct `RedisLimiter` and pass to `handler.NewMux`)
- **Interfaces**:
  - `handler.WithRateLimiter(limiter ratelimit.Limiter, defaults ratelimit.Limits) Option`
- **Dependencies**: `internal/ratelimit`, `internal/apikey`, `internal/fallback`.
- **Reuses**: `writeError`, `writeJSON`, `logChatRequest`.

---

## Data Models

### SQL Migration (`002_add_api_key_rate_limits.sql`)

```sql
ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS rpm_limit INTEGER CHECK (rpm_limit IS NULL OR rpm_limit > 0),
    ADD COLUMN IF NOT EXISTS tpm_limit INTEGER CHECK (tpm_limit IS NULL OR tpm_limit > 0);
```

### Redis Key & Lua Scripts

- **Key format**: `rl:{key_id}:{window_id}` where `window_id = floor(now_ms / 60000)` (fixed 1-minute UTC bucket).
- **Hash fields**: `rpm` (integer count), `tpm` (integer token count).
- **TTL**: `PEXPIRE key 120000` (2 minutes) set atomically on every allowed request in `allowScript`.
- **`allowScript`**:
  - Inputs: `KEYS[1] = "rl:" + keyID`, `ARGV = [nowMsArg, rpmLimit, tpmLimit, estimatedTokens, keyTTLMs]`.
  - Computes `nowMs` (from `ARGV[1]` if `> 0`, else Redis `TIME`), `windowID = math.floor(nowMs / 60000)`, `resetSec = max(1, math.ceil(((windowID + 1) * 60000 - nowMs) / 1000))`, `key = KEYS[1] .. ":" .. tostring(windowID)`.
  - Reads `curRPM`, `curTPM` (`0` if unset).
  - If `curRPM + 1 > rpmLimit` → returns `{0, "rpm", windowID, max(0, rpmLimit-curRPM), max(0, tpmLimit-curTPM), resetSec}` without mutating Redis.
  - Else if `curTPM + estimatedTokens > tpmLimit` → returns `{0, "tpm", windowID, max(0, rpmLimit-curRPM), max(0, tpmLimit-curTPM), resetSec}` without mutating Redis.
  - Else writes `HSET key rpm (curRPM+1) tpm (curTPM+estimatedTokens)` and `PEXPIRE key keyTTLMs`, returning `{1, "", windowID, max(0, rpmLimit-newRPM), max(0, tpmLimit-newTPM), resetSec}`.
- **`reconcileScript`**:
  - Inputs: `KEYS[1] = "rl:" + keyID + ":" + windowID`, `ARGV = [deltaTokens, tpmLimit]`.
  - If `EXISTS key == 0` → returns `{0, 0}` (never resurrects expired windows).
  - Computes `newTPM = max(0, curTPM + deltaTokens)`, writes `HSET key tpm newTPM` (leaving `rpm` and key TTL untouched), returns `{1, max(0, tpmLimit - newTPM)}`.

---

## Error Handling

- **Check order in `handleChatCompletions`**:
  1. `apiKeyFromContext` (set by `requireAPIKey` middleware)
  2. `decodeChatRequest` (`413` / `400`)
  3. `validateChatRequest` (`400`)
  4. `apikey.AllowsModel` (`403`)
  5. `limiter.Allow` (`429` on reject; fail-open on Redis error with `FailOpen: true`)
  6. `exec.Execute`
  7. Post-response `limiter.Reconcile` (skipped when `limiter == nil` or `dec.FailOpen`)
- **Actual token resolution on success**: If `res.Response.Usage.TotalTokens > 0`, use `TotalTokens`; else if `PromptTokens + CompletionTokens > 0`, use `PromptTokens + CompletionTokens`; else retain the pre-flight reservation (skip `Reconcile` / `delta = 0`, preventing upstreams that omit `usage` from bypassing TPM limits, per `RL-12`). When positive `actualTokens` is present, compute `delta = actualTokens - dec.ReservedTokens` and call `Reconcile` (skipping Redis round-trip if `delta == 0`).
- **`Limiter.Allow` and `Limiter.Reconcile` error & logging contract**:
  - `RedisLimiter.Allow`: returns `(Decision{}, ErrInvalidInput)` without touching Redis if `keyID == ""`, `limits.RPM <= 0`, `limits.TPM <= 0`, or `estimatedTokens < 0`; returns `(Decision{Allowed: true, FailOpen: true}, err)` on any Redis or script-reply error. `RedisLimiter` does **not** log errors itself — it returns `err` to the caller so errors are logged exactly once with full request context.
  - `RedisLimiter.Reconcile`: returns `(0, false, ErrInvalidInput)` if `keyID == ""` or `limitTPM <= 0`; returns `(0, false, err)` on any Redis or script-reply error (without logging inside `RedisLimiter`).
  - `handleChatCompletions` is the **single owner** of `RL-14` and `RL-15` structured error logs (`slog.Error` with `request_id`, `tenant_id`, `key_id`, `key_prefix`, `op`, `error`, never logging plaintext API keys or prompts). If `limiter.Allow` returns `err != nil` (whether `dec.FailOpen` from Redis or any error from a `Limiter` implementation), `handleChatCompletions` logs the structured error, treats the request as fail-open (never emitting a malformed `429`), forwards to `exec.Execute`, omits `X-RateLimit-*` headers, and skips post-response `Reconcile`. If `limiter.Reconcile` returns `err != nil`, `handleChatCompletions` logs the structured error and proceeds with the already-decided HTTP response using pre-flight header values.
- **Reconciliation/refund context**: Derive `reconcileCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 500*time.Millisecond)` so client disconnects (`context.Canceled`) or upstream deadlines (`context.DeadlineExceeded`) do not abort the TPM refund in Redis.
- **Header writing**:
  - When Redis evaluated the request (`!dec.FailOpen`), write all 6 `X-RateLimit-*` headers before `WriteHeader` (using the post-reconciliation `remainingTPM` when `Reconcile` returns `ok == true`, otherwise pre-flight `dec.RemainingTPM`).
  - On `429`, also set `Retry-After: strconv.Itoa(dec.ResetSeconds)`.
  - On `dec.FailOpen`, omit `X-RateLimit-*` and `Retry-After` headers.
  - When `context.Canceled` happens on the client connection and `handleChatCompletions` writes no HTTP response, still run the TPM refund before returning.

---

## Must never

| # | Mechanism |
| --- | --- |
| N1 | `handleChatCompletions` calls `limiter.Allow` before `exec.Execute` and returns HTTP `429` immediately when `!dec.Allowed`; `exec.Execute`, fallback targets, and circuit breaker are unreachable on that branch (`app/backend/internal/handler/chat.go`). |
| N2 | `RedisLimiter.Allow` runs a single atomic Redis Lua script (`allowScript`) that checks `curRPM + 1 > rpmLimit` and increments `rpm` in one uninterruptible server execution (`app/backend/internal/ratelimit/limiter.go`). |
| N3 | Both Lua scripts key Redis state strictly under `rl:{key_id}:{window_id}`, preventing any key from reading or mutating another key's counters (`app/backend/internal/ratelimit/limiter.go`). |
| N4 | `requireAPIKey` wraps `handleChatCompletions`, and inside `handleChatCompletions`, `decodeChatRequest`, `validateChatRequest`, and `apikey.AllowsModel` all execute and return early before `limiter.Allow` is invoked (`app/backend/internal/handler/health.go`, `chat.go`). |

---

## Risks & Concerns

| Concern | Location (file:line) | Impact | Mitigation |
| --- | --- | --- | --- |
| Client cancel/timeout cancels `r.Context()`, which would abort Redis TPM refund | `app/backend/internal/handler/chat.go:88` | Reserved prompt tokens leak in Redis when upstream fails due to timeout or client disconnect. | Use `context.WithTimeout(context.WithoutCancel(r.Context()), 500*time.Millisecond)` for `Reconcile`/refund calls. |
| Changing `handler.NewMux` positional parameters would break existing unit tests across `handler/` and `cmd/gateway/` | `app/backend/internal/handler/health.go:27` | Unnecessary churn across unrelated Phase 1 tests. | Wire rate limiting through functional option `handler.WithRateLimiter(limiter, defaults)` matching `WithClock`. |
| `PostgresStore` has 4 separate SQL queries (`Create`, `GetByHash`, `List` x2, `Revoke`) + `scanRecord` with hardcoded column lists | `app/backend/internal/apikey/postgres.go:39` | Missing `rpm_limit`/`tpm_limit` in any query causes scan mismatch or lost limits on read/revoke. | Update all 4 queries and `scanRecord` together and cover all SQL paths in `apikey` tests (and live Postgres test when `TEST_DATABASE_URL` is set). |
| `store_test.go` checks `loadMigrations()` ordering | `app/backend/internal/store/store_test.go:46` | Migration naming must sort after `001_create_api_keys.sql`. | Name migration `002_add_api_key_rate_limits.sql` and assert both migrations and `rpm_limit`/`tpm_limit` constraints in `store_test.go`. |

---

## Tech Decisions (only non-obvious ones)

| Decision | Choice | Rationale |
| --- | --- | --- |
| Rate limiter placement | Inside `handleChatCompletions` via `handler.WithRateLimiter` option rather than outer HTTP middleware | Avoids double-reading/buffering `r.Body` to estimate prompt tokens and guarantees `decode`/`validate`/`AllowsModel` run strictly before quota consumption (`N4`). |
| Synchronous bounded reconciliation | Run `Reconcile` synchronously with a 500ms `WithoutCancel` timeout before writing the HTTP response | Keeps `X-RateLimit-Remaining-Tokens` accurate after completion, avoids detached goroutine leaks on shutdown, and keeps tests deterministic while adding <1ms local Redis overhead. |
| Single `Reconcile` method for both success delta and failure refund | `Reconcile(ctx, keyID, windowID, delta, limitTPM)` with `delta = actual - reserved` on success and `delta = -reserved` on failure | Eliminates duplicate Lua scripts while satisfying both `RL-12` and `RL-13` with identical clamping and expired-key semantics. |
| Guard `limits` bounds in `EffectiveLimits` and `Allow` | Validate `keyID != ""`, `RPM > 0`, `TPM > 0`, and `estimatedTokens >= 0` in `Allow` (returning `(Decision{}, ErrInvalidInput)` without calling Redis) | Prevents division/comparison bugs or infinite blocking if a caller passes invalid limits; `handleChatCompletions` logs and fails open on any `Allow` error instead of emitting a malformed `429`. |
