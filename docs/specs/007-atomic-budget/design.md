# Atomic Monthly Budget Enforcement Design

**Spec**: `docs/specs/007-atomic-budget/spec.md`
**Status**: Approved
**Reviewed**: review.md

---

## Architecture Overview

Atomic monthly budget enforcement follows the same single-package Redis Lua pattern established by `internal/ratelimit` and `internal/breaker`, paired with PostgreSQL persistence (`internal/store`, `internal/apikey`) and a lightweight in-memory pricing cache (`internal/budget`).

- **Hot path (`Reserve`)**: one Redis round-trip (`reserveScript`) using server `TIME` to derive `YYYY-MM` UTC and atomically check/increment `budget:{key_id}:{YYYY-MM}`. On a cold hash (`EXISTS == 0`), the script returns status `-1` with the authoritative `billing_month`; Go reads PostgreSQL `budget_usage`, hydrates Redis via `HSETNX` (`hydrateScript`), and retries `reserveScript` once.
- **Fail-closed**: for keys with an effective monthly budget `> 0`, any Redis or rehydration PostgreSQL error returns `503 budget_unavailable` without invoking upstream providers.
- **Post-response reconciliation (`Reconcile` / `Refund`)**: runs with `context.WithoutCancel` and a `500ms` timeout (Redis) / `2s` timeout (PostgreSQL). On success, reconciles Redis delta, checks single-shot 80% soft-limit, and upserts `budget_usage` in PostgreSQL. On upstream failure/cancellation, refunds reserved microdollars in Redis only (zero DB increment).

```mermaid
sequenceDiagram
    participant C as Client
    participant H as handler/chat.go
    participant RL as ratelimit.RedisLimiter
    participant B as budget.RedisEnforcer
    participant R as Redis (Lua)
    participant PG as PostgreSQL (budget_usage / model_pricing)
    participant U as fallback.Executor

    C->>H: POST /v1/chat/completions
    H->>H: auth (401), decode (400/413), validate (400), model (403)
    H->>RL: Allow (429 if exceeded)
    H->>B: PriceFor(req.Model) (60s PricingCache)
    B-->>H: input/output micro-USD per 1M
    H->>B: Reserve(keyID, budget, estCost)
    B->>R: reserveScript(key, now, budget, estCost, ttl)
    alt Cache miss (EXISTS == 0)
        R-->>B: {-1, billingMonth, 0, 0, ""}
        B->>PG: GetUsage(keyID, billingMonth)
        PG-->>B: spent, softAlerted
        B->>R: hydrateScript (HSETNX epoch, spent, soft_limit_alerted)
        B->>R: reserveScript (retry once)
    end
    alt Over budget
        R-->>B: {0, billingMonth, spent, 0, epoch}
        B-->>H: Allowed=false
        H->>RL: refund TPM (if reserved)
        H-->>C: 402 budget_exceeded
    else Redis/PG error
        B-->>H: err (fail-closed)
        H->>RL: refund TPM (if reserved)
        H-->>C: 503 budget_unavailable
    else Permitted
        R-->>B: {1, billingMonth, newSpent, softTriggered, epoch}
        B-->>H: Decision
        H->>U: Execute(req)
        alt Upstream error / cancel
            H->>RL: refund TPM
            H->>B: Refund(keyID, dec) -> Redis only (epoch-checked)
            H-->>C: upstream error
        else Upstream success
            H->>RL: reconcile TPM
            H->>B: PriceFor(resp.Model || req.Model)
            H->>B: Reconcile(keyID, dec, actualCost) -> Redis + PG
            H-->>C: 200 OK (+ X-Budget-* headers, X-Budget-Warning if first >= 80%)
        end
    end
```

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| Redis Lua + server `TIME` pattern | `app/backend/internal/ratelimit/limiter.go` | Mirror `redis.Scripter`, `Config.Clock`, `asInt64`/`asString` helpers, and single structured error logging in handler. |
| Token estimation | `app/backend/internal/ratelimit/limiter.go` | Reuse `ratelimit.EstimatePromptTokens(req.Messages)` for pre-flight prompt cost estimation. |
| Embedded migrations | `app/backend/internal/store/migrate.go` | Add `003_add_atomic_budget.sql` to `internal/store/migrations/` (auto-applied via `//go:embed`). |
| Virtual API key store | `app/backend/internal/apikey/apikey.go`, `postgres.go` | Add `MonthlyBudgetMicroUSD *int64` to `apikey.Record` and all four SQL queries (`Create`, `GetByHash`, `List`, `Revoke`). |
| Config parsing | `app/backend/internal/config/config.go` | Add `parseBoundedNonNegativeInt64` for `DEFAULT_MONTHLY_BUDGET_MICRO_USD` and default input/output price env vars. |
| Admin & chat handlers | `app/backend/internal/handler/admin.go`, `chat.go`, `health.go` | Add `handler.WithBudgetEnforcer(enforcer, defaults)`, reuse `writeError`, `logChatRequest`, `resolveActualTokens`, `reconcileTPM`. |

### Integration Points

| System | Integration Method |
| --- | --- |
| `cmd/gateway/main.go` | Wire `budgetStore := budget.NewPostgresStore(pool)`, `prices := budget.NewPricingCache(budgetStore, budget.PricingConfig{Fallback: defaultPrice})`, `enforcer, err := budget.NewRedisEnforcer(rdb, budgetStore, prices, budget.Config{})`, and pass `handler.WithBudgetEnforcer(enforcer, budget.Defaults{MonthlyBudgetMicroUSD: cfg.DefaultMonthlyBudgetMicroUSD})` into `handler.NewMux`. |
| `internal/handler/chat.go` | Run budget check immediately after `ratelimit.Allow` and before `exec.Execute`; refund TPM on `402`/`503` budget rejection. |
| `internal/handler/admin.go` | Accept/validate optional `monthly_budget_micro_usd` on `POST /admin/keys` and expose it in all key responses. |
| PostgreSQL | Migration `003_add_atomic_budget.sql` adds `api_keys.monthly_budget_micro_usd`, `model_pricing`, and `budget_usage`. |

---

## Components

### Migration `003_add_atomic_budget.sql`

- **Purpose**: Schema extension for per-key budgets, versioned model pricing with seeds, and durable monthly usage tracking (`BUD-02`).
- **Location**: `app/backend/internal/store/migrations/003_add_atomic_budget.sql`
- **Details**:
  - `ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS monthly_budget_micro_usd BIGINT CHECK (monthly_budget_micro_usd IS NULL OR monthly_budget_micro_usd > 0);`
  - `CREATE TABLE IF NOT EXISTS model_pricing` with `PRIMARY KEY (model, effective_from)`, non-negative `BIGINT` input/output prices per 1M tokens.
  - Seed rows (`effective_from = '2026-01-01T00:00:00Z'`, `ON CONFLICT DO NOTHING`): `mock` (`0`/`0`), `gpt-4o-mini` (`150000`/`600000`), `gpt-4o` (`2500000`/`10000000`), `gpt-4.1-mini` (`400000`/`1600000`).
  - `CREATE TABLE IF NOT EXISTS budget_usage` with `PRIMARY KEY (key_id, billing_month)`, foreign key `REFERENCES api_keys(id) ON DELETE CASCADE`, `spent_micro_usd BIGINT NOT NULL DEFAULT 0 CHECK (spent_micro_usd >= 0)`, `soft_limit_alerted_at TIMESTAMPTZ`, `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`.

### Package `internal/budget`

- **Purpose**: Pure budget resolution, integer cost math, pricing cache, PostgreSQL usage/pricing store, and Redis Lua atomic enforcer (`BUD-05`..`BUD-16`).
- **Location**: `app/backend/internal/budget/`
  - `budget.go` — constants (`MaxBudgetMicroUSD = 9_000_000_000_000`, `MaxPriceMicroUSDPer1M = 1_000_000_000`, `DefaultKeyTTL = 35 * 24 * time.Hour`, `DefaultPricingCacheTTL = 60 * time.Second`, `DefaultPricingErrorBackoff = 15 * time.Second`), types, and pure helpers:
    - `type Defaults struct { MonthlyBudgetMicroUSD int64 }`
    - `type Price struct { InputMicroUSDPer1M, OutputMicroUSDPer1M int64 }`
    - `type UsageRecord struct { SpentMicroUSD int64; SoftLimitAlertedAt *time.Time }`
    - `type Decision struct { Allowed bool; BillingMonth string; Epoch string; LimitMicroUSD int64; SpentMicroUSD int64; ReservedMicroUSD int64; SoftLimitTriggered bool }`
    - `type ReconcileResult struct { OK bool; SpentMicroUSD int64; SoftLimitTriggered bool }`
    - `type Enforcer interface { PriceFor(ctx context.Context, model string) Price; Reserve(ctx context.Context, keyID string, budgetMicroUSD, estimatedMicroUSD int64) (Decision, error); Reconcile(ctx context.Context, keyID string, dec Decision, actualMicroUSD int64) (ReconcileResult, error); Refund(ctx context.Context, keyID string, dec Decision) (bool, error) }`
    - `type UsageStore interface { GetUsage(ctx context.Context, keyID, billingMonth string) (UsageRecord, error); AddUsage(ctx context.Context, keyID, billingMonth string, spentDeltaMicroUSD int64, softAlertedAt *time.Time) error }`
    - `type PricingStore interface { ListActivePrices(ctx context.Context, at time.Time) (map[string]Price, error) }`
    - `EffectiveBudget(keyBudget *int64, defaultBudget int64) int64`
    - `CalculateCostMicroUSD(promptTokens, completionTokens int, p Price) int64` — clamps negative token counts and negative price fields to `0` before computing ceiling cost via `divmod` (`q := n / 1_000_000; r := n % 1_000_000; q*price + (r*price + 999_999)/1_000_000`).
  - `pricing.go` — `PricingCache` configured by `PricingConfig{TTL time.Duration; ErrorBackoff time.Duration; Fallback Price; Clock func() time.Time}` wrapping `PricingStore` with `sync.RWMutex` and `PriceFor(ctx, model) Price`. On DB error, advances `nextRefresh = now.Add(ErrorBackoff)` (default `15s`), retains last-loaded map if non-empty (else uses `Fallback`), and logs one `WARN` via `slog.Default()` per failed refresh.
  - `postgres.go` — `PostgresStore` (`pgxpool.Pool`, `2s` query timeout) implementing `UsageStore` and `PricingStore`.
    - `GetUsage`: returns zero `UsageRecord{}` when no row exists (`pgx.ErrNoRows`).
    - `AddUsage`: `INSERT INTO budget_usage (key_id, billing_month, spent_micro_usd, soft_limit_alerted_at, updated_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (key_id, billing_month) DO UPDATE SET spent_micro_usd = budget_usage.spent_micro_usd + EXCLUDED.spent_micro_usd, soft_limit_alerted_at = COALESCE(budget_usage.soft_limit_alerted_at, EXCLUDED.soft_limit_alerted_at), updated_at = EXCLUDED.updated_at`.
    - `ListActivePrices`: `SELECT DISTINCT ON (model) model, input_micro_usd_per_1m, output_micro_usd_per_1m FROM model_pricing WHERE effective_from <= $1 ORDER BY model, effective_from DESC`.
  - `enforcer.go` — `NewRedisEnforcer(client redis.Scripter, usage UsageStore, prices *PricingCache, cfg Config) (*RedisEnforcer, error)` where `Config{KeyTTL time.Duration; Clock func() time.Time}`. Implements `Enforcer` without logging (caller `handler/chat.go` owns single structured error logging), using three Lua scripts:
    - `reserveScript`: reads `TIME` (unless `nowMs != 0` from injected clock) and derives `YYYY-MM` UTC via integer `civil_from_days`. If `EXISTS key == 0`, returns `{-1, billingMonth, 0, 0, ""}`. Reads `epoch`, `spent_micro_usd`, `soft_limit_alerted`. If `spent + est > budget`, returns `{0, billingMonth, spent, 0, epoch}`. Otherwise writes `newSpent = spent + est`, checks `newSpent * 5 >= budget * 4 and alerted == 0` (sets `soft_limit_alerted = 1`, `softTriggered = 1`), refreshes `EXPIRE` to `3024000`, returns `{1, billingMonth, newSpent, softTriggered, epoch}`.
    - `hydrateScript`: executes `HSETNX key epoch <randomHex>`, `HSETNX key spent_micro_usd <spent>`, `HSETNX key soft_limit_alerted <0|1>`, and `EXPIRE key <ttlSec>` only when `TTL key < 0`.
    - `reconcileScript`: args `(delta, actualMicroUSD, budget, epoch, isRefund, resetSoftIfRefunded)`. If `EXISTS key == 0`, returns `{0, 0, 0}`. Reads `curEpoch`, `spent_micro_usd`, `soft_limit_alerted`.
      - If `curEpoch ~= epoch`: when `isRefund == 1`, returns `{0, spent, 0}` (never subtracts an orphaned reservation from a newly hydrated hash — `N2`); when `isRefund == 0`, adds `actualMicroUSD` (not `delta`) directly to `spent_micro_usd` so the new hash does not stay under-counted (`N5`).
      - If `curEpoch == epoch`: updates `newSpent = max(0, spent + delta)`.
      - When `isRefund == 1` and `resetSoftIfRefunded == 1`: sets `soft_limit_alerted = 0` so a failed/refunded request that crossed 80% on reserve does not suppress the next genuine crossing (`N3`).
      - When `isRefund == 0` and `budget > 0 and newSpent * 5 >= budget * 4 and alerted == 0`: sets `soft_limit_alerted = 1` and `softTriggered = 1`.
      - Returns `{1, newSpent, softTriggered}`.
    - `Refund`: calls `reconcileScript` with `delta = -dec.ReservedMicroUSD`, `actualMicroUSD = 0`, `budget = 0`, `epoch = dec.Epoch`, `isRefund = 1`, `resetSoftIfRefunded = btoi(dec.SoftLimitTriggered)`. Never calls `UsageStore.AddUsage` (`N4`).
    - `Reconcile`: calls `reconcileScript` with `delta = actualMicroUSD - dec.ReservedMicroUSD`, `actualMicroUSD = actualMicroUSD`, `budget = dec.LimitMicroUSD`, `epoch = dec.Epoch`, `isRefund = 0`, `resetSoftIfRefunded = 0`. Computes `softTriggered := dec.SoftLimitTriggered || scriptSoftTriggered`. Whenever `actualMicroUSD > 0 || softTriggered`, calls `UsageStore.AddUsage(ctx, keyID, dec.BillingMonth, actualMicroUSD, softAlertedAt)` (even if Redis `reconcileScript` errored or returned `OK=false`). If both Redis and PostgreSQL fail, returns `errors.Join(redisErr, pgErr)`.
- **Dependencies**: `github.com/redis/go-redis/v9` (`AD-001`), `github.com/jackc/pgx/v5/pgxpool` (`AD-002`), Go stdlib.
- **Reuses**: Same `redis.Scripter` interface and `Clock` injection as `internal/ratelimit/limiter.go`.

### Config Extensions (`internal/config/config.go`)

- Add `DefaultMonthlyBudgetMicroUSD int64` (default `0`, bounds `0..9_000_000_000_000`).
- Add `DefaultInputPriceMicroUSDPer1M int64` (default `1_000_000`, bounds `0..1_000_000_000`).
- Add `DefaultOutputPriceMicroUSDPer1M int64` (default `3_000_000`, bounds `0..1_000_000_000`).
- Uses `parseBoundedNonNegativeInt64`.

### API Key Extensions (`internal/apikey/`)

- Add `MonthlyBudgetMicroUSD *int64` (`json:"monthly_budget_micro_usd"`) to `apikey.Record`.
- Update `Create`, `GetByHash`, `List`, `Revoke`, and `scanRecord` in `internal/apikey/postgres.go`.

### HTTP Handler Extensions (`internal/handler/`)

- `health.go`: add `WithBudgetEnforcer(enforcer budget.Enforcer, defaults budget.Defaults)` option on `NewMux`.
- `admin.go`: add `MonthlyBudgetMicroUSD *int64` to `createAPIKeyRequest`; validate `1..9_000_000_000_000` via `validateOptionalBudget`.
- `chat.go`:
  - After `ratelimit.Allow` succeeds (or fails open) and before `exec.Execute`:
    - Resolve `effectiveBudget := budget.EffectiveBudget(keyRec.MonthlyBudgetMicroUSD, budgetDefaults.MonthlyBudgetMicroUSD)`.
    - If `enforcer != nil && effectiveBudget > 0`:
      - Resolve `price := enforcer.PriceFor(r.Context(), req.Model)`.
      - Estimate `estCost := budget.CalculateCostMicroUSD(estTokens, 0, price)` (reusing `estTokens := ratelimit.EstimatePromptTokens(req.Messages)` computed unconditionally when either limiter or enforcer is enabled).
      - Call `enforcer.Reserve(r.Context(), keyRec.ID, effectiveBudget, estCost)`.
      - On error: refund rate limiter TPM (if reserved), log structured error (`request_id`, `tenant_id`, `key_id`, `key_prefix`, `op`, `error`), return `503 budget_unavailable`, stop (`BUD-15`).
      - On `!dec.Allowed`: refund rate limiter TPM (if reserved), set `X-Budget-Limit-Micro-USD`, `X-Budget-Remaining-Micro-USD`, `X-Budget-Billing-Month`, log `WARN` (`chat request budget exceeded`), return `402 budget_exceeded`, stop (`BUD-09`).
      - On `dec.Allowed`: set `X-Budget-*` headers (deferring `X-Budget-Warning` and the `WARN` log until post-response `Reconcile` succeeds so failed/refunded calls never emit a false warning).
  - On `exec.Execute` error/cancellation: call `refundBudget(r.Context(), enforcer, reqID, keyRec, budgetDec)` (`context.WithoutCancel`, `500ms` timeout).
  - On `exec.Execute` success:
    - If `usage.PromptTokens >= 0 && usage.CompletionTokens >= 0 && (usage.PromptTokens > 0 || usage.CompletionTokens > 0)`: resolve price by `res.Response.Model` (falling back to `req.Model` if blank) and compute `actualCost := budget.CalculateCostMicroUSD(usage.PromptTokens, usage.CompletionTokens, price)`.
    - Otherwise (missing, zero, or negative usage field): retain `budgetDec.ReservedMicroUSD` per `BUD-11`.
    - Call `reconcileBudget(...)` (`context.WithoutCancel`, `2s` timeout covering Redis + DB): updates `X-Budget-Remaining-Micro-USD`, and if `reconcileRes.SoftLimitTriggered` (which includes `budgetDec.SoftLimitTriggered || scriptSoftTriggered`), sets `X-Budget-Warning: soft_limit_reached` and emits `WARN` `budget_soft_limit_reached`. All writes happen before `writeJSON`.

---

## Data Models

### PostgreSQL `model_pricing` & `budget_usage`

```sql
ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS monthly_budget_micro_usd BIGINT
        CHECK (monthly_budget_micro_usd IS NULL OR monthly_budget_micro_usd > 0);

CREATE TABLE IF NOT EXISTS model_pricing (
    model                      TEXT NOT NULL,
    input_micro_usd_per_1m     BIGINT NOT NULL CHECK (input_micro_usd_per_1m >= 0),
    output_micro_usd_per_1m    BIGINT NOT NULL CHECK (output_micro_usd_per_1m >= 0),
    effective_from             TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (model, effective_from)
);

CREATE TABLE IF NOT EXISTS budget_usage (
    key_id                TEXT NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    billing_month         TEXT NOT NULL CHECK (billing_month ~ '^[0-9]{4}-[0-9]{2}$'),
    spent_micro_usd       BIGINT NOT NULL DEFAULT 0 CHECK (spent_micro_usd >= 0),
    soft_limit_alerted_at TIMESTAMPTZ,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (key_id, billing_month)
);
```

### Redis Hash `budget:{key_id}:{YYYY-MM}`

- Fields:
  - `epoch`: random hex string initialized once per hash lifecycle via `HSETNX`
  - `spent_micro_usd`: non-negative integer string
  - `soft_limit_alerted`: `"0"` or `"1"`
- TTL: `3024000` seconds (35 days)

---

## Error Handling

- Check order before any budget write: `401` -> `400`/`413` -> `400` -> `403` -> `429` -> `402`/`503` -> upstream.
- `402` or `503` from budget refunds any TPM reservation taken by the rate limiter on the same request while keeping RPM (matching `RL-13`).
- `reserveScript` retry happens at most once after `hydrateScript`; a second cache miss returns an error so `Reserve` fails closed (`503`).
- Post-response `Reconcile` and `Refund` errors are logged once by `handler/chat.go` (never inside `internal/budget`) and never fail the already-decided HTTP response.

---

## Must never

| # | Mechanism |
| --- | --- |
| N1 | In `handler/chat.go`, `!dec.Allowed` writes `402` and returns immediately before `exec.Execute` is called. |
| N2 | `reserveScript` runs atomically inside Redis Lua using integer microdollars (`BIGINT` / bounded `<= 9e12`, zero `float64` balance math); `CalculateCostMicroUSD` uses overflow-safe integer `divmod` ceiling math. |
| N3 | Both `reserveScript` and `reconcileScript` atomically guard `soft_limit_alerted == 0` -> `1` in Redis Lua; `Reconcile` persists `soft_limit_alerted_at` whenever `dec.SoftLimitTriggered \|\| scriptSoftTriggered` via `COALESCE(existing, EXCLUDED)` (even when `actualMicroUSD == 0` or Redis `Reconcile` errors), and `Refund` resets `soft_limit_alerted = 0` when `dec.SoftLimitTriggered && curEpoch == dec.Epoch` while deferring `WARN`/header until `Reconcile`. |
| N4 | Budget `Reserve` executes only after `401`/`400`/`413`/`403`/`429` checks pass; upstream errors/cancellations invoke `Refund` (Redis decrement clamped `>= 0`) and never call `UsageStore.AddUsage`. |
| N5 | On Redis hash miss (`EXISTS == 0`), `reserveScript` returns `-1`; Go fetches `budget_usage` from PostgreSQL and populates Redis via `hydrateScript` (`HSETNX`) before retrying `reserveScript` (failing closed `503` if PostgreSQL fails). |

---

## Risks & Concerns

| Concern | Location | Impact | Mitigation |
| --- | --- | --- | --- |
| Gregorian `YYYY-MM` calculation in Redis Lua 5.1 (no `os.date`) | `internal/budget/enforcer.go` | Wrong billing month around month/leap-year boundaries | Use Howard Hinnant's exact integer `civil_from_days` algorithm in Lua and unit-test month rollovers (`2024-02-29`, `2026-12-31 -> 2027-01-01`). |
| Rate limiter TPM held when budget rejects with `402`/`503` | `internal/handler/chat.go` | Rejected request wastes caller's TPM quota | Call `reconcileTPM(..., -rlDec.ReservedTokens)` on budget `402`/`503` before returning. |
| `reconcileScript` key deleted/evicted or rehydrated between `Reserve` and `Reconcile`/`Refund` | `internal/budget/enforcer.go` | Orphaned `Refund` subtracts from another request's reservation (`N2`), or `Reconcile` applies relative `delta` leaving Redis under-counted (`N5`) | `hydrateScript` sets `epoch` via `HSETNX`. `reconcileScript` checks `curEpoch == epoch`: on mismatch, `Refund` is a no-op and `Reconcile` adds `actualMicroUSD` (not `delta`). `Reconcile` also always writes `actualMicroUSD` to PostgreSQL `budget_usage`. |
| Negative upstream `usage` fields | `internal/provider/openai.go`, `internal/handler/chat.go`, `internal/budget/budget.go` | Negative cost credits budget or fails PG `CHECK` constraint | `chat.go` treats negative `prompt_tokens`/`completion_tokens` as missing usage (retaining `reserved_micro_usd`); `CalculateCostMicroUSD` clamps negative inputs to `0`. |
| Degraded PostgreSQL during pricing refresh | `internal/budget/pricing.go` | Hot-path requests stall on `2s` DB timeouts after TTL expires | Advance `nextRefresh` by `ErrorBackoff` (`15s`) on error and log one `WARN` per failed refresh inside `PricingCache`. |
| Integer overflow in `tokens * price_micro_usd_per_1m` | `internal/budget/budget.go` | Wraparound to negative cost | Compute ceiling via `divmod` (`q := tokens / 1e6; r := tokens % 1e6; q*price + (r*price + 1e6 - 1)/1e6`). |
| Local Windows host lacks `gcc` for `-race` | host environment | `-race` cannot run locally | Run `go test -v ./...` locally and `-race` in Linux CI (`.github/workflows/ci.yml`), matching `docs/specs/STATE.md`. |

---

## Tech Decisions (only non-obvious ones)

| Decision | Choice | Rationale |
| --- | --- | --- |
| Cold-start detection inside `reserveScript` | Return `{-1, billingMonth}` when `EXISTS == 0`, hydrate via `HSETNX`, retry once | Keeps the hot path to 1 Redis RTT while eliminating race overwrites during concurrent cold starts. |
| Billing month derivation in Lua | Pure integer `civil_from_days` from Redis `TIME` seconds | Redis Lua sandbox omits `os.date`; keeps multi-instance gateways synchronized to Redis server UTC clock. |
| `mock` / zero-cost `AddUsage` skip | Skip DB upsert when `actualMicroUSD == 0 && !softTriggered` | Avoids unnecessary PostgreSQL write amplification for free mock calls. |
| No `float64` anywhere in budget math | Integer microdollars (`BIGINT` / `int64` / Lua exact ints `<= 9e12`) | Satisfies `N2` with exact 80% check (`spent * 5 >= budget * 4`) and zero rounding drift. |
