# Fallback Chains and Redis-Backed Circuit Breaker Design

**Spec**: `docs/specs/003-fallback-and-circuit-breaker/spec.md`
**Status**: Draft
**Reviewed**: review.md

---

## Architecture Overview

Requests continue entering `POST /v1/chat/completions` via Go's stdlib `net/http` `ServeMux`. The handler delegates upstream execution to a new `internal/fallback.Executor`, which iterates over an ordered slice of `provider.Provider` targets, enforces a per-attempt timeout (`context.WithTimeout`), and consults a shared `internal/breaker.Breaker` backed by Redis (`github.com/redis/go-redis/v9`, per `AD-001`) using atomic Lua scripts.

`handler.NewMux(p)` remains intact for backwards compatibility with existing tests by wrapping `p` in a single-target `fallback.Executor` with a `nil` breaker; `cmd/gateway/main.go` wires `handler.NewMuxWithExecutor(...)` with the Redis-backed breaker and configured chain.

```mermaid
sequenceDiagram
    participant C as Client
    participant H as handler.chat
    participant E as fallback.Executor
    participant B as breaker.RedisBreaker
    participant R as Redis (cb:{provider})
    participant P1 as Provider 1
    participant P2 as Provider 2

    C->>H: POST /v1/chat/completions
    H->>E: Execute(ctx, req)
    E->>B: Allow(ctx, P1)
    B->>R: EVAL allowScript
    R-->>B: {allowed=0, state="open"}
    B-->>E: Permit{Allowed: false}
    Note over E: Skip P1 (skippedOpen++, fallbackCount++)
    E->>B: Allow(ctx, P2)
    B->>R: EVAL allowScript
    R-->>B: {allowed=1, state="closed"}
    B-->>E: Permit{Allowed: true}
    E->>P2: ChatCompletion(attemptCtx, req)
    P2-->>E: 200 ChatResponse
    E->>B: RecordSuccess(outcomeCtx, P2, token)
    B->>R: EVAL recordSuccessScript
    E-->>H: Result{Resp, Provider: P2, FallbackCount: 1, SkippedOpenCount: 1}
    H-->>C: 200 + X-Gateway-Provider/Model/Fallback-Count
```

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| `provider.Provider` / `provider.Error` | `app/backend/internal/provider/provider.go` | Unchanged contract; `*provider.Error` `StatusCode` drives retryable vs non-retryable classification (`FB-02`, `FB-04`, `CB-04`). |
| `provider.Mock` / `provider.MockConfig` | `app/backend/internal/provider/mock.go` | Add optional `Name string` field (default `"mock"`) so multiple named mocks work in a single fallback chain. |
| `config.LoadFrom` + parsers | `app/backend/internal/config/config.go` | Reuse `parseDuration` and `lookup` pattern to parse and validate fallback/breaker env vars (`FB-08`). |
| `handler.NewMux`, `writeError`, `logChatRequest` | `app/backend/internal/handler/health.go`, `chat.go` | Keep `NewMux(p)` delegating to single-provider executor; extend `logChatRequest` with `skipped_open_count` and map `ErrAllProvidersUnavailable` to `503`. |

### Integration Points

| System | Integration Method |
| --- | --- |
| `cmd/gateway/main.go` | Parse `cfg.RedisURL` with `redis.ParseURL`, create `*redis.Client` (deferred `Close()`), construct `breaker.RedisBreaker`, build ordered mock providers from `cfg.FallbackChain`, mount via `handler.NewMuxWithExecutor`. |
| Redis (`docker-compose.yml`) | Single hash key per provider: `cb:{provider}`, accessed exclusively through atomic `EVAL` Lua scripts with `KEYS[1]` explicitly passed. `redis.Options` sets `DialTimeout: 1s`, `ReadTimeout: 500ms`, `WriteTimeout: 500ms`, `MaxRetries: 0` so an unreachable Redis fails open promptly (`CB-09`). |

---

## Components

### 1. `internal/breaker` (Distributed Circuit Breaker)

- **Purpose**: Manages `CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED` state transitions atomically in Redis with fail-open behavior and structured transition logging.
- **Location**: `app/backend/internal/breaker/breaker.go` (plus `breaker_test.go`).
- **Interfaces**:
  - `State` string type: `StateClosed = "closed"`, `StateOpen = "open"`, `StateHalfOpen = "half-open"`.
  - `Config` struct:
    - `FailureThreshold int` (default `5`, must be `> 0`)
    - `Cooldown time.Duration` (default `30s`, must be `> 0`)
    - `HalfOpenMaxProbes int` (default `1`, must equal `1` per `FB-08`, `CB-05`, `N4`)
    - `ProbeLease time.Duration` (must be `> 0` and must exceed the caller's per-attempt timeout; default `max(attemptTimeout*2, 10s)`)
    - `KeyTTL time.Duration` (derived if zero: `max(2*Cooldown, 60s)`)
    - `Clock func() time.Time` (optional, default `nil` — when `nil`, Lua scripts read Redis server `TIME` to avoid multi-instance clock skew; when non-nil in tests, Go passes Unix ms to Lua for deterministic progression)
  - `Config.Validate() error` — enforces `FailureThreshold > 0`, `Cooldown > 0`, `HalfOpenMaxProbes == 1`, `ProbeLease > 0` (`FB-08`).
  - `Permit` struct: `Allowed bool`, `State State`, `Token string`, `IsProbe bool`, `FailOpen bool`.
  - `Breaker` interface:
    - `Allow(ctx context.Context, provider string) (Permit, error)`
    - `RecordSuccess(ctx context.Context, provider string, token string) error`
    - `RecordFailure(ctx context.Context, provider string, token string) error`
    - `ReleaseProbe(ctx context.Context, provider string, token string) error`
  - `RedisBreaker` struct constructed via `NewRedisBreaker(client redis.Scripter, cfg Config) (*RedisBreaker, error)`.
- **Dependencies**: `github.com/redis/go-redis/v9` (`redis.Scripter` / `redis.NewScript`), stdlib `crypto/rand`, `encoding/hex`, `log/slog`, `time`, `context`, `fmt`.
- **Reuses**: Stdlib `log/slog` JSON logging convention from `cmd/gateway/main.go`.

#### Redis Data Model (`KEYS[1] = "cb:" + provider`)

Hash fields:

| Field | Type | Description |
| --- | --- | --- |
| `state` | string | `"closed"`, `"open"`, or `"half-open"` |
| `failures` | integer string | Consecutive retryable failures while `closed` |
| `open_until_ms` | integer string | Unix epoch milliseconds when `open` cooldown expires |
| `probe_token` | string | Random 16-byte hex lease token held by the active `half-open` probe (empty when unleased) |
| `probe_until_ms` | integer string | Unix epoch milliseconds when the active `half-open` probe lease expires |

Every mutating Lua script calls `redis.call("PEXPIRE", KEYS[1], keyTTLMs)` to clean up abandoned provider keys.

#### Atomic Lua Scripts (Exact Transition Rules)

In production (`Clock == nil`), Go passes `nowMs = 0` and the Lua script computes `nowMs` from Redis server `TIME` (`local t = redis.call("TIME"); nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)`), eliminating clock skew across gateway instances (`N3`, `N4`, `CB-02`, `CB-05`). In unit tests with an injected `Clock`, Go passes a positive `nowMs`.

1. **`allowScript`** (`KEYS[1]`, `ARGV`: `nowMs`, `probeToken`, `probeLeaseMs`, `keyTTLMs`):
   - Missing key or `state == "closed"`: return `{1, "closed", "", ""}`.
   - `state == "open"`:
     - If `nowMs < open_until_ms`: return `{0, "open", "", ""}` (`CB-02`, `N3`).
     - Else: set `state="half-open"`, `probe_token=probeToken`, `probe_until_ms=nowMs+probeLeaseMs`, `PEXPIRE`, return `{1, "half-open", probeToken, "open"}` (`CB-03`).
   - `state == "half-open"`:
     - If `probe_token == ""` or `nowMs >= probe_until_ms`: set `probe_token=probeToken`, `probe_until_ms=nowMs+probeLeaseMs`, `PEXPIRE`, return `{1, "half-open", probeToken, ""}`.
     - Else: return `{0, "half-open", "", ""}` (`CB-05`, `N4`).
2. **`recordSuccessScript`** (`KEYS[1]`, `ARGV`: `token`, `keyTTLMs`):
   - Missing key or `state == "closed"`: if `failures > 0`, set `failures=0`, `PEXPIRE`; return `{"closed", ""}` (`CB-08`).
   - `state == "half-open"` and `token != ""` and `probe_token == token`: set `state="closed"`, `failures=0`, `open_until_ms=0`, `probe_token=""`, `probe_until_ms=0`, `PEXPIRE`; return `{"closed", "half-open"}` (`CB-06`).
   - Otherwise (stale token or already `open`): no-op, return `{state, ""}`.
3. **`recordFailureScript`** (`KEYS[1]`, `ARGV`: `nowMs`, `threshold`, `cooldownMs`, `token`, `keyTTLMs`):
   - `state == "half-open"`:
     - If `token != ""` and `probe_token == token`: set `state="open"`, `failures=threshold`, `open_until_ms=nowMs+cooldownMs`, `probe_token=""`, `probe_until_ms=0`, `PEXPIRE`; return `{"open", "half-open"}` (`CB-07`).
     - Otherwise: no-op, return `{state, ""}`.
   - `state == "open"`: no-op (prevents in-flight requests from extending an already-open cooldown), return `{"open", ""}`.
   - Missing key or `state == "closed"`:
     - Increment `failures`.
     - If `failures >= threshold`: set `state="open"`, `failures=failures`, `open_until_ms=nowMs+cooldownMs`, `probe_token=""`, `probe_until_ms=0`, `PEXPIRE`; return `{"open", "closed"}` (`CB-01`).
     - Else: set `state="closed"`, `failures=failures`, `PEXPIRE`; return `{"closed", ""}`.
4. **`releaseProbeScript`** (`KEYS[1]`, `ARGV`: `token`, `keyTTLMs`):
   - `state == "half-open"` and `token != ""` and `probe_token == token`: set `probe_token=""`, `probe_until_ms=0`, `PEXPIRE`; return `{1}` (`CB-04`).
   - Otherwise: return `{0}`.

Whenever a script returns a non-empty `from_state`, `RedisBreaker` logs via `slog.Default()`:
- `to_state == "closed"`: `Info("circuit breaker state changed", "provider", p, "from_state", from, "to_state", to)`
- otherwise: `Warn("circuit breaker state changed", "provider", p, "from_state", from, "to_state", to)`

On any Redis error inside `Allow`, `RedisBreaker` logs `Error("circuit breaker redis error; failing open", "provider", p, "op", "allow", "error", err)` and returns `Permit{Allowed: true, FailOpen: true}, err` (`CB-09`). On Redis errors inside `RecordSuccess`, `RecordFailure`, `ReleaseProbe`, it logs `Error("circuit breaker redis error", "provider", p, "op", op, "error", err)` and returns `err` without failing the client request.

---

### 2. `internal/fallback` (Ordered Fallback Executor)

- **Purpose**: Executes `provider.ChatRequest` across an ordered list of providers with per-attempt timeouts, circuit-breaker admission/outcome hooks, and accurate fallback/skip counters.
- **Location**: `app/backend/internal/fallback/executor.go` (plus `executor_test.go`).
- **Interfaces**:
  - `ErrAllProvidersUnavailable = errors.New("all providers unavailable")`.
  - `Config` struct: `AttemptTimeout time.Duration` (default `10s`, must be `> 0`).
  - `Result` struct: `Response provider.ChatResponse`, `Provider string`, `FallbackCount int`, `SkippedOpenCount int`.
  - `AttemptError` struct: `Err error`, `Provider string`, `FallbackCount int`, `SkippedOpenCount int` (implements `Error()` and `Unwrap()`).
  - `Executor` struct constructed via `New(cfg Config, providers []provider.Provider, br breaker.Breaker) (*Executor, error)`. Validates `cfg.AttemptTimeout > 0` and `len(providers) > 0` (`FB-08`).
  - `Execute(ctx context.Context, req provider.ChatRequest) (Result, error)`.
- **Dependencies**: `internal/provider`, `internal/breaker`, stdlib `context`, `errors`, `time`.
- **Execution Rules**:
  - `outcomeCtx()` derives `context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)` so Redis outcome updates are bounded and not dropped if the client disconnects immediately after upstream completion.
  - Track `failuresOrSkips := 0`, `skippedOpen := 0`, `attempted := false`, `lastProvider := ""`, `lastFallbackCount := 0`, and `var lastErr error`.
  - Before each provider target, check `ctx.Err()`:
    - `context.Canceled`: stop immediately and return `AttemptError{Err: context.Canceled, Provider: lastProvider, FallbackCount: lastFallbackCount, SkippedOpenCount: skippedOpen}` (when `!attempted`, `lastProvider` is `""` and `lastFallbackCount` is `skippedOpen`) (`FB-05`, `OBS-01`, `N2`).
    - `context.DeadlineExceeded` (parent context expired): stop immediately and return `AttemptError` wrapping `lastErr` (if `attempted`) or `context.DeadlineExceeded` (when `!attempted`, `Provider: ""`, `FallbackCount: skippedOpen`).
  - Call `allowCtx, allowCancel := context.WithTimeout(ctx, 500*time.Millisecond); permit, _ := e.breaker.Allow(allowCtx, name); allowCancel()` when `e.breaker != nil`. If `ctx.Err() != nil` after `Allow` returns, stop immediately instead of dispatching upstream on a dead parent context. If `!permit.Allowed`, increment `skippedOpen` and `failuresOrSkips`, and continue to next provider (`CB-02`, `CB-05`, `N3`, `N4`).
  - Immediately before invoking `p.ChatCompletion(attemptCtx, req)`, set `attempted = true`, `lastProvider = name`, and `lastFallbackCount = failuresOrSkips` so `OBS-01` always reflects the attempted provider and the count of failed/skipped targets *preceding* it, even on mid-call cancel or `4xx`.
  - Invoke `p.ChatCompletion(attemptCtx, req)` under `attemptCtx, cancel := context.WithTimeout(ctx, e.cfg.AttemptTimeout); cancel()`.
  - Error classification (evaluated strictly in this order):
    1. `errors.Is(ctx.Err(), context.Canceled)` or `errors.Is(callErr, context.Canceled)` -> non-retryable client cancel: if `permit.IsProbe && e.breaker != nil && !permit.FailOpen`, call `ReleaseProbe`; return `AttemptError{Err: context.Canceled, Provider: lastProvider, FallbackCount: lastFallbackCount, SkippedOpenCount: skippedOpen}` (`FB-05`, `CB-04`, `N2`).
    2. `errors.Is(ctx.Err(), context.DeadlineExceeded)` -> parent request deadline expired (not an upstream per-attempt timeout): if `permit.IsProbe && e.breaker != nil && !permit.FailOpen`, call `ReleaseProbe`; stop the loop and return `AttemptError{Err: context.DeadlineExceeded, Provider: lastProvider, FallbackCount: lastFallbackCount, SkippedOpenCount: skippedOpen}` (`FB-03`).
    3. `*provider.Error` with `StatusCode >= 400 && StatusCode < 500 && StatusCode != 429` -> non-retryable client `4xx`: if `permit.IsProbe && e.breaker != nil && !permit.FailOpen`, call `ReleaseProbe`; return `AttemptError{Err: callErr, Provider: lastProvider, FallbackCount: lastFallbackCount, SkippedOpenCount: skippedOpen}` (`FB-04`, `CB-04`, `N1`).
    4. Everything else (`429`, `5xx`, per-attempt `attemptCtx` `DeadlineExceeded` while `ctx.Err() == nil`, non-`*provider.Error` error) -> retryable: if `e.breaker != nil && !permit.FailOpen`, call `RecordFailure`; record `lastErr = callErr`, increment `failuresOrSkips`, and continue to the next target.
  - After the loop finishes with no success:
    - If `!attempted`: return `AttemptError{Err: ErrAllProvidersUnavailable, Provider: "", FallbackCount: skippedOpen, SkippedOpenCount: skippedOpen}` (`FB-06`, `OBS-01`).
    - Else: return `AttemptError{Err: lastErr, Provider: lastProvider, FallbackCount: lastFallbackCount, SkippedOpenCount: skippedOpen}` (`FB-07`, `OBS-01`).

---

### 3. `internal/provider` (`Mock` naming)

- **Purpose**: Allow multiple mock providers in one chain to carry distinct names for `cb:{provider}` and `X-Gateway-Provider`.
- **Location**: `app/backend/internal/provider/mock.go`.
- **Change**: Add `Name string` field to `MockConfig`; `Mock.Name()` returns `strings.TrimSpace(m.cfg.Name)` if non-empty, else `"mock"`.

---

### 4. `internal/config` (Fallback & Circuit Breaker Config)

- **Purpose**: Load and validate fallback chain and circuit breaker settings at startup (`FB-08`).
- **Location**: `app/backend/internal/config/config.go`.
- **New fields in `Config`**:
  - `FallbackChain []string` — env `FALLBACK_CHAIN` (comma-separated names). Matches existing `config.go` convention: when unset or blank (`!ok || strings.TrimSpace(raw) == ""`), defaults to `[]string{"mock"}`. When non-empty, splits on `,`, trims each entry, and rejects empty segments (e.g. `"mock-a,"`), names outside `[a-zA-Z0-9_-]+`, or duplicate names (`FB-08`).
  - `AttemptTimeout time.Duration` — env `ATTEMPT_TIMEOUT`, default `10s`, must be `> 0`.
  - `CBFailureThreshold int` — env `CB_FAILURE_THRESHOLD`, default `5`, must be `> 0`.
  - `CBCooldown time.Duration` — env `CB_COOLDOWN`, default `30s`, must be `> 0`.
  - `CBHalfOpenMaxProbes int` — env `CB_HALF_OPEN_MAX_PROBES`, default `1`, must equal `1` (matches `FB-08`, `CB-05`, `N4`).
  - `CBProbeLease time.Duration` — env `CB_PROBE_LEASE`, default `max(AttemptTimeout*2, 10s)`, must be `> AttemptTimeout` so a slow active probe cannot expire mid-call (`N4`, `CB-05`).
  - `MockTargets map[string]MockTargetConfig` — where `MockTargetConfig` has fields `{ Latency time.Duration; ErrorStatus int; ResponseText string }`. For each target name in `FallbackChain`, reads optional `FALLBACK_TARGET_<NAME>_LATENCY`, `FALLBACK_TARGET_<NAME>_ERROR_STATUS`, `FALLBACK_TARGET_<NAME>_RESPONSE_TEXT` (with `<NAME>` uppercased and `-` replaced by `_`), falling back to global `MOCK_LATENCY`, `MOCK_ERROR_STATUS`, `MOCK_RESPONSE_TEXT`.

---

### 5. `internal/handler` (HTTP Integration)

- **Purpose**: Route `POST /v1/chat/completions` through `fallback.Executor`, emit accurate `X-Gateway-*` headers, map `ErrAllProvidersUnavailable` to `503`, and log `skipped_open_count`.
- **Location**: `app/backend/internal/handler/health.go`, `app/backend/internal/handler/chat.go`.
- **Changes**:
  - `NewMux(p provider.Provider)` builds a single-provider `fallback.New(fallback.Config{AttemptTimeout: defaultHandlerAttemptTimeout}, []provider.Provider{p}, nil)` and delegates to `NewMuxWithExecutor(exec)`. Note: `defaultHandlerAttemptTimeout = 10s` matches `FB-03`.
  - `NewMuxWithExecutor(exec *fallback.Executor) *http.ServeMux` wires `GET /healthz` and `POST /v1/chat/completions`.
  - On `exec.Execute` result or `*fallback.AttemptError`:
    - Set `X-Gateway-Provider` (empty string when all targets were skipped as `OPEN`, per `OBS-01`), `X-Gateway-Model`, and `X-Gateway-Fallback-Count` (`strconv.Itoa(fallbackCount)`).
    - Map `fallback.ErrAllProvidersUnavailable` to HTTP `503`, `type: "server_error"`, `code: "all_providers_unavailable"` (`FB-06`).
    - Existing mappings for `context.Canceled`, `context.DeadlineExceeded`, `*provider.Error`, and generic error remain unchanged (`FB-04`, `FB-05`, `FB-07`).
    - `logChatRequest` includes `"fallback_count"` and `"skipped_open_count"` (`OBS-02`).

---

## Error Handling

- Check order in `fallback.Executor.Execute`: parent `ctx.Err()` -> `breaker.Allow` -> `attemptCtx` call -> classify error (`Canceled` -> non-retryable `4xx` -> retryable).
- `Allow` Redis failure logs and fails open (`Permit{Allowed: true, FailOpen: true}`). Because `FailOpen` is true, `RecordSuccess`/`RecordFailure`/`ReleaseProbe` are skipped for that attempt rather than issuing doomed writes against an unreachable Redis.
- `server.WriteTimeout` in `cmd/gateway/main.go`: dynamically sized to `max(15*time.Second, cfg.AttemptTimeout*time.Duration(len(cfg.FallbackChain))+5*time.Second)` so a primary timing out at `AttemptTimeout` never causes `net/http` to truncate the fallback response (`FB-02`, `FB-03`, `N5`).

---

## Must never

| # | Mechanism |
| --- | --- |
| N1 | `isNonRetryable4xx(err)` guard in `fallback.Executor.Execute` stops the loop immediately and invokes `ReleaseProbe` (never `RecordFailure` or next target) for `*provider.Error` with `400 <= StatusCode < 500 && StatusCode != 429`. |
| N2 | `errors.Is(ctx.Err(), context.Canceled)` / `errors.Is(callErr, context.Canceled)` guard in `fallback.Executor.Execute` stops the loop immediately before/after calls and invokes `ReleaseProbe` (never `RecordFailure` or next target). |
| N3 | `allowScript` checks `if state == "open" and nowMs < open_until_ms then return {0, "open", "", ""}` atomically inside Redis; `fallback.Executor` skips `p.ChatCompletion` whenever `!permit.Allowed`. |
| N4 | `allowScript` runs atomically on Redis single-threaded script execution: only the first caller sees `open_until_ms <= nowMs` or empty/expired `probe_token` and receives a unique `probeToken`; all concurrent callers receive `{0, "half-open", "", ""}` until the probe completes or `probe_until_ms` expires. |
| N5 | `fallback.Executor.Execute` returns `AttemptError{Err: ErrAllProvidersUnavailable}` (`503`) when `!attempted` and `AttemptError{Err: lastErr}` (never `nil`) when all attempted providers failed; `handleChatCompletions` only calls `writeJSON(w, http.StatusOK, resp)` when `err == nil`. |

---

## Risks & Concerns

| Concern | Location (`file:line`) | Impact | Mitigation |
| --- | --- | --- | --- |
| `http.Server.WriteTimeout` is hardcoded to `15s`, which is shorter than 2x default `AttemptTimeout` (`10s`) | `app/backend/cmd/gateway/main.go:48` | A slow primary timing out at `10s` only leaves `5s` for the fallback before the server drops the write connection. | `cmd/gateway/main.go` sizes `WriteTimeout` to `max(15*time.Second, cfg.AttemptTimeout*time.Duration(len(cfg.FallbackChain))+5*time.Second)`. |
| CI (`ci.yml`) has no Redis service container | `.github/workflows/ci.yml:13` | Integration tests requiring a live Docker Redis would fail in CI. | Use `github.com/alicebob/miniredis/v2` (test-only dependency, real `gopher-lua` execution over TCP) so `go test -race ./...` exercises the real `go-redis/v9` + Lua scripts in CI, and optionally honor `REDIS_TEST_URL` when running locally against Docker Redis. |
| `miniredis/v2` adds a test-only dependency | `app/backend/go.mod` | Adds one indirect/test module beyond `go-redis/v9`. | Flagged in Tech Decisions for approval with `tasks.md`. |
| Duplicate provider names in `FALLBACK_CHAIN` | `app/backend/internal/config/config.go` | Two entries sharing a name would share the same Redis key `cb:{provider}` unexpectedly. | Reject duplicate target names in `config.LoadFrom` validation (`FB-08`). |
| `RecordSuccess`/`RecordFailure` called right as client hangs up | `app/backend/internal/fallback/executor.go` | Using the canceled request `ctx` would fail Redis state updates and prevent opening/closing the breaker. | Derive `context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)` for outcome recording. |

---

## Tech Decisions

| Decision | Choice | Rationale |
| --- | --- | --- |
| Redis client | `github.com/redis/go-redis/v9` | Project-level decision recorded in `docs/specs/STATE.md` (`AD-001`). |
| Atomic state machine | 4 small embedded Lua scripts via `redis.NewScript` on hash `cb:{provider}` | Guarantees zero race conditions across concurrent requests and multiple gateway instances with a single round-trip per admission/outcome. |
| Test Redis backend | `github.com/alicebob/miniredis/v2` (test-only) | Runs real Lua scripts over TCP inside `go test -race ./...` with zero Docker dependency in CI; supports `FastForward` / injected `Clock` deterministically. |
| Per-target mock env vars | `FALLBACK_TARGET_<UPPER_SNAKE>_LATENCY`, `_ERROR_STATUS`, `_RESPONSE_TEXT` | Clean, predictable override per target without changing existing `MOCK_*` defaults. |
