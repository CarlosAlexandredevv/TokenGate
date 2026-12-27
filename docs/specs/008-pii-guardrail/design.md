# Pre-Flight PII Guardrail Design

**Spec**: `docs/specs/008-pii-guardrail/spec.md`
**Status**: Approved
**Reviewed**: review.md

---

## Architecture Overview

A stdlib-only `internal/pii` package detects and optionally redacts structured PII (CPF, CNPJ, credit card, email, phone) across all chat request messages in memory, with zero new dependencies and zero external I/O. Per-key policy overrides live in `api_keys.pii_policy` (nullable `TEXT` column added by embedded migration `004`), falling back to `DEFAULT_PII_POLICY` (default `off`). The guardrail runs in `POST /v1/chat/completions` immediately after `403 model_not_allowed` and strictly before rate limiting (`429`), budget enforcement (`402`), and upstream provider execution.

```mermaid
sequenceDiagram
    participant C as Client
    participant H as Handler (/v1/chat/completions)
    participant P as internal/pii
    participant RL as Rate Limiter (Redis)
    participant B as Budget Enforcer (Redis/PG)
    participant E as Fallback Executor

    C->>H: POST /v1/chat/completions
    H->>H: Auth (401), JSON/Schema (400/413), Model Scope (403)
    H->>P: Evaluate(req.Messages, EffectivePolicy(keyRec.PIIPolicy, defaultPolicy))
    alt policy == off
        P-->>H: Action="off", Count=0
    else policy == block and Count > 0
        P-->>H: Action="blocked", Count, Types (sorted)
        H-->>C: 422 pii_detected + X-Gateway-PII-* headers
    else policy == redact and Count > 0
        P-->>H: Action="redacted", Count, Types, copied redacted Messages
        H->>RL: Allow(estTokens from redacted Messages)
        H->>B: Reserve(estCost from redacted Messages)
        H->>E: Execute(redacted req)
        E-->>H: ChatResponse (unmodified)
        H-->>C: 200 + X-Gateway-PII-* headers
    else Count == 0 (clean under block or redact)
        P-->>H: Action="none", Count=0
        H->>RL: Allow
        H->>B: Reserve
        H->>E: Execute(req)
        H-->>C: 200 + X-Gateway-PII-* headers
    end
```

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| `config.LoadFrom` & `parseLogLevel` | `app/backend/internal/config/config.go` | Mirror case-insensitive trimmed enum parsing for `DEFAULT_PII_POLICY`. |
| `store.Migrate` (`//go:embed`) | `app/backend/internal/store/migrate.go` | Automatically applies new `004_add_api_key_pii_policy.sql` in sorted order (per `AD-002`). |
| `apikey.Record` & `PostgresStore` | `app/backend/internal/apikey/apikey.go`, `postgres.go` | Add nullable `PIIPolicy *string` field (`json:"pii_policy"`) and include column in `Create`, `GetByHash`, `List`, `Revoke`, and `scanRecord`. |
| `handler.NewMux` options & `admin.go` | `app/backend/internal/handler/health.go`, `admin.go` | Add `WithDefaultPIIPolicy(policy string)` option; validate optional `pii_policy` in `handleCreateAPIKey` matching `validateOptionalRateLimit` / `validateOptionalBudget`. |
| `handler.chat.go` error/log helpers | `app/backend/internal/handler/chat.go` | Reuse `writeError` (`422 invalid_request_error` / `pii_detected`) and mirror `logRateLimitRejection`/`logBudgetRejection` with `logPIIRejection` (no raw PII). |
| `provider.Message` | `app/backend/internal/provider/provider.go` | Pass `[]provider.Message` directly to `pii.Evaluate` to avoid duplicating message DTOs. |

### Integration Points

| System | Integration Method |
| --- | --- |
| PostgreSQL (`api_keys`) | Embedded migration `004_add_api_key_pii_policy.sql` adds nullable `pii_policy TEXT CHECK (pii_policy IS NULL OR pii_policy IN ('off', 'block', 'redact'))`. |
| Admin API (`/admin/keys*`) | `createAPIKeyRequest` accepts optional `pii_policy *string`; `apikey.Record` serializes `pii_policy` on create, list, and revoke responses. |
| Gateway startup (`cmd/gateway/main.go`) | Passes `handler.WithDefaultPIIPolicy(cfg.DefaultPIIPolicy)` to `handler.NewMux`. |
| Chat hot path (`handler/chat.go`) | Runs `pii.Evaluate` right after `apikey.AllowsModel` and before `ratelimit.EstimatePromptTokens`, `limiter.Allow`, `enforcer.Reserve`, and `exec.Execute`. |

---

## Components

### PII Policy & Detector (`internal/pii`)

- **Purpose**: Parse/resolve PII policies, detect structured PII with check-digit validation and overlap-free resolution, and perform deterministic one-way redaction across `[]provider.Message`.
- **Location**: `app/backend/internal/pii/pii.go` (tests in `app/backend/internal/pii/pii_test.go`)
- **Interfaces**:
  - Constants:
    - Policies: `PolicyOff = "off"`, `PolicyBlock = "block"`, `PolicyRedact = "redact"`
    - Categories: `TypeCNPJ = "cnpj"`, `TypeCPF = "cpf"`, `TypeCreditCard = "credit_card"`, `TypeEmail = "email"`, `TypePhone = "phone"`
    - Actions: `ActionOff = "off"`, `ActionNone = "none"`, `ActionBlocked = "blocked"`, `ActionRedacted = "redacted"`
  - `Result`:
    - `Evaluated bool`
    - `Action string` (`off`, `none`, `blocked`, `redacted`)
    - `Count int` (total matched PII occurrences across all messages)
    - `Types []string` (deduplicated, alphabetically sorted category names; empty/nil when `Count == 0`)
    - `Messages []provider.Message` (copied slice with redacted content when `Action == ActionRedacted`; otherwise the input slice)
  - `ParsePolicy(raw string) (string, error)` - trims and lowercases `raw`; accepts only `off`, `block`, `redact`; returns error for empty or unknown strings.
  - `EffectivePolicy(keyPolicy *string, defaultPolicy string) string` - returns `*keyPolicy` if non-nil (and non-empty), otherwise `defaultPolicy` (defaulting to `PolicyOff` if blank).
  - `Evaluate(messages []provider.Message, policy string) Result` - runs policy evaluation:
    - Trims and lowercases `policy` before switching; empty or `PolicyOff` returns `{Evaluated: true, Action: ActionOff, Count: 0, Messages: messages}` without scanning.
    - Any unrecognized non-empty `policy` string is treated as `PolicyBlock` (fail-closed) so a typo or unnormalized value never silently forwards raw PII (`N1`).
    - Scans `messages[0..n-1]` in order. If zero matches across all messages, returns `{Evaluated: true, Action: ActionNone, Count: 0, Messages: messages}`.
    - If effective policy is `PolicyBlock`, returns `{Evaluated: true, Action: ActionBlocked, Count: total, Types: sortedTypes, Messages: messages}` (never populates redacted content).
    - If effective policy is `PolicyRedact`, replaces matches across a newly allocated copy of `messages` using a request-scoped `map[string]string` keyed by `<type>:<normalized>` and per-type counter starting at `1` (`[CPF_1]`, `[CNPJ_1]`, `[EMAIL_1]`, `[PHONE_1]`, `[CREDIT_CARD_1]`), returning `{Evaluated: true, Action: ActionRedacted, Count: total, Types: sortedTypes, Messages: copied}`.
- **Scanning & Validation Rules**:
  - Compiled package-level `regexp.Regexp` patterns (RE2, linear-time, no backtracking).
  - Boundary helper `isDigit(b byte) bool` checked explicitly at `start-1` and `end` for numeric detectors so adjacent tokens separated by punctuation (`,`, `;`, `/`, newline) are both matched without swallowing delimiters.
  - Candidate struct: `{start, end, priority int, typ, normalized string}`.
  - Priority order (lower wins; tie-break by longer `end-start`, then earlier `start`):
    1. Priority `1`: Formatted CNPJ (`\d{2}\.\d{3}\.\d{3}/\d{4}-\d{2}` + `validCNPJ`), Formatted CPF (`\d{3}\.\d{3}\.\d{3}-\d{2}` + `validCPF`), Email (`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`, normalized via `strings.ToLower(strings.TrimSpace(raw))`).
    2. Priority `2`: Credit card — match maximal separator-delimited numeric runs (`\d+(?:[ -]\d+)*`) with non-digit outer boundaries, split each run into digit-group spans, and evaluate every consecutive group window `[i..j]` whose stripped digit count is `13..19`, `!allSameDigit`, and `validLuhn` (rejecting a window immediately preceded by `'+'` only when its stripped digit count is `<= 15`, so 16–19 digit cards preceded by `'+'` are still caught while E.164 numbers stay `phone`). Contiguous single-group digit blobs `> 19` digits are skipped.
    3. Priority `3`: Unformatted CNPJ (`\d{14}`, non-digit bounded, `!allSameDigit`, `validCNPJ`).
    4. Priority `4`: Unformatted CPF (`\d{11}`, non-digit bounded, `!allSameDigit`, `validCPF`).
    5. Priority `5`: Phone (non-digit bounded):
       - Brazilian pattern: `(?:\+?55[ -]?)?(?:\([1-9]{2}\)[ -]?|[1-9]{2}[ -]?)(?:9\d{4}[ -]?\d{4}|[2-5]\d{3}[ -]?\d{4})`. Reject matches containing none of `+`, `(`, `)`, `' '`, or `'-'` (so bare 10–11 digit order IDs are ignored while `1198765-4321`, `113456-7890`, `(11)987654321`, and `+55 (11) 98765-4321` all match), and require `text[start-1] != '+'` when the match does not start with `'+'`.
       - International E.164 pattern: match maximal runs `\+\d+(?:[ -]\d+)*` (preceded by non-digit and not `'+'`), split into digit-group spans, and evaluate consecutive windows `[0..j]` starting at group `0` (immediately after `'+'`) whose stripped digit count is `10..15` with non-digit outer edges. Trailing numeric tokens (e.g., `+1 415 555 0199 12345`) leave the valid E.164 prefix intact; contiguous single-group blobs `> 15` digits after `'+'` are skipped.
  - Overlap filter: sort candidates by `(priority ASC, (end-start) DESC, start ASC)`, greedily accept each candidate that does not overlap any accepted span (`cand.end <= a.start || cand.start >= a.end`), then sort accepted spans by `start ASC`.
  - Check-digit validators (pure integer math on digit bytes):
    - `allSameDigit(digits string) bool`
    - `validCPF(digits string) bool` (length 11, `!allSameDigit`, two mod-11 check digits)
    - `validCNPJ(digits string) bool` (length 14, `!allSameDigit`, two mod-11 check digits with weights `[5,4,3,2,9,8,7,6,5,4,3,2]` and `[6,5,4,3,2,9,8,7,6,5,4,3,2]`)
    - `validLuhn(digits string) bool` (length 13–19, `!allSameDigit`, standard Luhn mod-10 checksum)
  - Normalization: `digitsOnly(raw)` for CPF, CNPJ, credit card, and phone; `strings.ToLower(strings.TrimSpace(raw))` for email.
  - Note on `phone` matching `12345678901` (bare 11 digits): rejected because none of `+`, `(`, `)`, `' '`, or `'-'` is present.
  - Note on `email` matching `foo@bar.com.` (trailing period): stops before `.` automatically.
  - Note on `credit_card` vs `phone`: a `+`-prefixed 13–15 digit international phone is rejected as a card candidate (preceded by `'+'` and `<= 15` digits) and classified as `phone`, while a 16–19 digit card preceded by `'+'` is still detected as `credit_card`.
- **Dependencies**: Go standard library only (`regexp`, `sort`, `strconv`, `strings`).
- **Reuses**: `provider.Message`.

### Config (`internal/config`)

- **Purpose**: Load and validate `DEFAULT_PII_POLICY`.
- **Location**: `app/backend/internal/config/config.go`
- **Changes**:
  - Add `DefaultPIIPolicy string` field to `Config`.
  - Add `parsePIIPolicy(lookup)` calling `pii.ParsePolicy`; when env var is unset or blank, default to `pii.PolicyOff`; otherwise return error naming `DEFAULT_PII_POLICY`.
- **Dependencies**: `internal/pii`.

### Migration & API Key Store (`internal/store`, `internal/apikey`)

- **Purpose**: Persist nullable `pii_policy` on `api_keys`.
- **Location**:
  - `app/backend/internal/store/migrations/004_add_api_key_pii_policy.sql`
  - `app/backend/internal/apikey/apikey.go`
  - `app/backend/internal/apikey/postgres.go`
- **Changes**:
  - Migration SQL:
    ```sql
    ALTER TABLE api_keys
        ADD COLUMN IF NOT EXISTS pii_policy TEXT
            CHECK (pii_policy IS NULL OR pii_policy IN ('off', 'block', 'redact'));
    ```
  - Add `PIIPolicy *string \`json:"pii_policy"\`` to `apikey.Record`.
  - Update `Create`, `GetByHash`, `List`, `Revoke`, and `scanRecord` in `postgres.go` to read/write `pii_policy`.

### Admin & Chat Handlers (`internal/handler`)

- **Purpose**: Expose `pii_policy` on `/admin/keys*` and enforce pre-flight guardrail on `POST /v1/chat/completions`.
- **Location**:
  - `app/backend/internal/handler/health.go`
  - `app/backend/internal/handler/admin.go`
  - `app/backend/internal/handler/chat.go`
  - `app/backend/cmd/gateway/main.go`
- **Changes**:
  - `health.go`: add `defaultPIIPolicy string` to `muxConfig` (initialized to `pii.PolicyOff` in `NewMux`), add `WithDefaultPIIPolicy(policy string) Option` which normalizes via `strings.ToLower(strings.TrimSpace(policy))` (empty → `pii.PolicyOff`). Pass `cfg.defaultPIIPolicy` to `handleChatCompletionsWithAllGovernance` (keeping `handleChatCompletions`, `handleChatCompletionsWithRateLimiter`, and `handleChatCompletionsWithGovernance` intact as wrappers delegating with `pii.PolicyOff`).
  - `admin.go`: add `PIIPolicy *string \`json:"pii_policy"\`` to `createAPIKeyRequest`; validate non-nil `*req.PIIPolicy` via `pii.ParsePolicy` (reject invalid/blank with `400 invalid_request_error` / `invalid_request`) and pass canonical pointer to `keys.Create`.
  - `chat.go`:
    - Run `pii.Evaluate(req.Messages, pii.EffectivePolicy(keyRec.PIIPolicy, defaultPIIPolicy))` immediately after `apikey.AllowsModel` passes.
    - Set headers `X-Gateway-PII-Action` and `X-Gateway-PII-Count` unconditionally on every request evaluated by PII.
    - If `piiRes.Action == pii.ActionBlocked`:
      - Return `422` (`http.StatusUnprocessableEntity`), `type: "invalid_request_error"`, `code: "pii_detected"`, `message: "request blocked by pii guardrail: detected " + strings.Join(piiRes.Types, ", ")`.
      - Emit `logPIIRejection` (`WARN`, with `request_id`, `tenant_id`, `key_id`, `key_prefix`, `model`, `status: 422`, `pii_action`, `pii_count`, `pii_types`, `error_type`, `error_code` — zero raw PII).
      - Return immediately before `EstimatePromptTokens`, `limiter.Allow`, `enforcer.Reserve`, or `exec.Execute`.
    - If `piiRes.Action == pii.ActionRedacted`:
      - Set `req.Messages = piiRes.Messages` before `EstimatePromptTokens`, `limiter.Allow`, `enforcer.Reserve`, and `exec.Execute`.
    - Include `pii_action`, `pii_count`, and (when `piiRes.Count > 0`) `pii_types` in `logChatRequest` for all post-PII outcomes (`200`, `429`, `402`, `502`, `503`, `504`, etc.).
  - `cmd/gateway/main.go`: add `handler.WithDefaultPIIPolicy(cfg.DefaultPIIPolicy)` to `handler.NewMux(...)`.

---

## Data Models

```sql
-- app/backend/internal/store/migrations/004_add_api_key_pii_policy.sql
ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS pii_policy TEXT
        CHECK (pii_policy IS NULL OR pii_policy IN ('off', 'block', 'redact'));
```

```go
// internal/apikey/apikey.go (added field)
PIIPolicy *string `json:"pii_policy"`
```

**Relationships**: Nullable column on `api_keys`; `NULL` inherits `DEFAULT_PII_POLICY`. Existing rows remain `NULL` (`off` by default).

---

## Error Handling

- Check order in `POST /v1/chat/completions`: `401` auth → `400`/`413` JSON/schema → `403` `allowed_models` → PII guardrail (`422` on `block` match) → `429` rate limit → `402`/`503` budget → `exec.Execute` upstream.
- `redact` runs in memory and never fails (pure deterministic transformation).
- `block` returns `422` before any Redis or upstream call, so no rate-limit/budget rollback is required.
- Note: if a `redact` request is later rejected by `429`, `402`, or `503` or fails upstream, the response still retains `X-Gateway-PII-Action: redacted` and `X-Gateway-PII-Count: <n>`, and `appendPIIAttrs` emits `pii_action`, `pii_count`, and (when `Count > 0`) `pii_types` on `logRateLimitRejection`, `logBudgetRejection`, `logBudgetError` for `reserve` only (leaving `refund`/`reconcile` unchanged so attributes are not duplicated on `logChatRequest`), `logPIIRejection`, and `logChatRequest`.

---

## Must never

| # | Mechanism |
| --- | --- |
| N1 | `pii.Evaluate` runs unconditionally after `403` and before `exec.Execute`; `block` returns `422` immediately with no upstream call, and `redact` replaces `req.Messages` with a newly allocated redacted copy before `exec.Execute`. |
| N2 | Early `return` on `piiRes.Action == pii.ActionBlocked` sits strictly above `EstimatePromptTokens`, `limiter.Allow`, `enforcer.Reserve`, and `exec.Execute`, so neither Redis governance nor upstream/breaker is invoked. |
| N3 | `pii.Result` exposes only `Action`, `Count`, `Types` (fixed category constants), and (only for forwarding) `Messages`; `setPIIHeaders`, `writeError`, `logPIIRejection`, and `logChatRequest` never receive raw match strings or message content. |
| N4 | `validCPF` and `validCNPJ` enforce mod-11 check digits and `!allSameDigit`; `validLuhn` enforces Luhn checksum and `!allSameDigit`; phone regex requires `+` or separators and non-digit boundaries. |

---

## Risks & Concerns

| Concern | Location | Impact | Mitigation |
| --- | --- | --- | --- |
| Existing `api_keys` tests/in-memory stores | `app/backend/internal/handler/auth_test.go`, `admin_test.go` | Adding `PIIPolicy *string` to `apikey.Record` is backwards compatible; existing literals leave it `nil` (`NULL`). | Verify whole test suite via `go test ./...`. |
| E.164 phone with 13–15 digits colliding with credit card regex | `internal/pii/pii.go` | A `+`-prefixed international number could pass Luhn by coincidence and be tagged `credit_card`, while a blanket `'+'` guard would drop 16–19 digit cards preceded by `'+'`. | Reject credit card candidates immediately preceded by `'+'` only when their stripped digit count is `<= 15`. |
| Greedy scanning swallowing CVV/expiry or trailing digits | `internal/pii/pii.go` | Single RE2 match across `[ -]` fails Luhn or boundary checks and misses valid card/E.164 prefix. | Match maximal `\d+(?:[ -]\d+)*` / `\+\d+(?:[ -]\d+)*` runs and test consecutive digit-group windows (`13..19` for card, `10..15` from group `0` for E.164). |
| Formatted/unformatted BR phone with `+55 (11) 98765-4321` or `1198765-4321` vs bare `11987654321` | `internal/pii/pii.go` | Missing separator after DDD drops `1198765-4321`, while bare 11-digit order IDs cause false positives. | Single BR regex with optional separator after DDD plus explicit check requiring at least one of `+`, `(`, `)`, `' '`, or `'-'`. |
| `PII-13` missing `pii_*` attrs on `429`/`402`/`503` log paths | `app/backend/internal/handler/chat.go` | `logRateLimitRejection`, `logBudgetRejection`, and `reserve` `logBudgetError` return early instead of calling `logChatRequest`. | Use shared helper `appendPIIAttrs(attrs, piiRes)` in `logChatRequest`, `logPIIRejection`, `logRateLimitRejection`, `logBudgetRejection`, and `reserve`-path `logBudgetError` (leaving `refund`/`reconcile` unchanged). |

---

## Tech Decisions (only non-obvious ones)

| Decision | Choice | Rationale |
| --- | --- | --- |
| Detection engine | Go stdlib `regexp` (RE2) + explicit boundary checks + mod-11/Luhn validators | Zero new dependencies, linear-time matching (ReDoS-immune), sub-millisecond hot-path overhead. |
| Overlap resolution | Collect all valid candidate spans, sort by `(priority, length desc, start asc)`, greedily keep non-overlapping | Avoids fragile regex alternation ordering and guarantees deterministic single-count/single-redaction behavior. |
| Placeholder state | Request-scoped `map[string]string` + `[5]`/map per-category counters in `pii.Evaluate` | Zero shared mutable state, race-free under concurrent requests. |
| Existing `chat.go` test helper compatibility | Keep existing `handleChatCompletions*` wrappers delegating to `handleChatCompletionsWithAllGovernance(..., pii.PolicyOff)` | Avoids needless churn across `chat_test.go`, `ratelimit_test.go`, and `budget_test.go`. |
