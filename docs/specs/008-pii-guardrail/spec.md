# Pre-Flight PII Guardrail Specification

**Approved**: 2026-12-27 - user: "pode seguir"

## Problem Statement

TokenGate now enforces rate limiting (`006-rate-limiting`) and atomic monthly budgets (`007-atomic-budget`), but prompts containing sensitive personal data (CPF, CNPJ, email, phone numbers, credit card numbers) are still forwarded verbatim to external LLM providers. To satisfy Phase 2 privacy governance with zero extra dependencies or latency-heavy external calls, the gateway needs a deterministic, stdlib-only pre-flight PII guardrail configurable per API key (`off`, `block`, `redact`) that inspects every message before rate limiting, budgeting, or upstream dispatch, and never logs raw PII.

## Goals

- [ ] Persist optional per-API-key `pii_policy` (`off`, `block`, `redact`) in PostgreSQL via embedded migration `004`, expose it on the Admin key endpoints, and support a global `DEFAULT_PII_POLICY` env fallback (default `off`).
- [ ] Detect CPF, CNPJ, email, phone numbers, and credit card numbers across all chat message roles (`system`, `user`, `assistant`) using Go stdlib with algorithmic check-digit validation (mod-11 for CPF/CNPJ, Luhn for credit cards) and overlap-free span resolution.
- [ ] Enforce `block` (HTTP `422 pii_detected` before rate limit, budget, and upstream calls) and `redact` (deterministic per-request placeholders `[TYPE_N]`, forwarded to token estimation and upstream) with zero raw PII in logs, headers, or error payloads.

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
| --- | --- |
| Re-hydrating / restoring redacted PII placeholders in provider responses | User accepted one-way redaction (Q4) to keep the flow simple and prevent re-exposing sensitive data through model output. |
| Redacting or scanning provider response bodies (output guardrail) | Only pre-flight request inspection is in scope for this spec. |
| ML / NER / LLM-based free-text PII detection (names, addresses, medical notes) | Zero external dependencies and predictable sub-millisecond hot-path overhead; only structured identifiers are in scope. |
| Shared per-tenant PII policies (`tenants` table) or `PATCH /admin/keys/{id}` | Scoped per `key_id` matching `006` and `007`; key lifecycle remains create/list/revoke only. |
| Streaming SSE (`stream: true`) inspection | Deferred to the dedicated Phase 2 SSE spec. |
| Persisting PII audit events to PostgreSQL | Deferred to the async telemetry pipeline spec (Redis Streams + Go worker). |

---

## Must never

| # | Must never | Criterion |
| --- | --- | --- |
| N1 | Raw PII matching an enabled guardrail rule is forwarded to any upstream provider under `block` or `redact` policy | PII-09, PII-11 |
| N2 | A request blocked with HTTP `422 pii_detected` invokes any upstream provider or fallback chain, records a circuit breaker failure, or consumes RPM/TPM rate limit or monthly budget | PII-10 |
| N3 | Structured logs, HTTP response headers, or `422` error envelopes contain raw PII values or message content | PII-13, PII-14 |
| N4 | Invalid identifier sequences (CPF/CNPJ with invalid mod-11 check digits, credit cards failing Luhn, or all-identical repeated digits) trigger false-positive detections | PII-06, PII-07 |

## External behavior

None - PII detection, validation, and redaction run entirely in-process using the Go standard library; no third-party service is called.

## Assumptions & Open Questions

Every ambiguity is resolved or recorded here - nothing is left silently unclear.

Only what no quoted reply settles: low-stakes defaults proposed for confirmation when approving this spec.

| Assumption / decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- |
| Normalization & deduplication for `redact` placeholders | Normalize numeric types (CPF, CNPJ, phone, credit card) to digits-only and email to trimmed lowercase before assigning per-category 1-based indexes (`[CPF_1]`, `[EMAIL_1]`, etc.) in order of first appearance across `messages[0..n-1]`. | Ensures `123.456.789-09` and `12345678909` (or `Ana@Ex.com` and `ana@ex.com`) inside one request share the same placeholder without leaking formatting differences. | y - Q6 delegated |
| Overlap resolution priority across detectors | Scan non-overlapping matches using longest/most-specific priority: formatted CNPJ/CPF and email, credit card (13-19 digits passing Luhn), unformatted CNPJ (14 digits passing mod-11), unformatted CPF (11 digits passing mod-11), then phone. | Prevents a 16-digit card or 14-digit CNPJ from being partially sliced as a CPF or phone, and checks 11-digit CPF mod-11 before falling back to 11-digit BR mobile phone. | y - Q6 delegated |
| Phone matching boundary & formats | Require non-digit boundaries and match either Brazilian phones (`+55`/`55` optional, DDD `[1-9]{2}`, 8-digit landline `[2-5]\d{3}-?\d{4}` or 9-digit mobile `9\d{4}-?\d{4}` with optional parens/space/hyphen separators; bare unformatted 10-11 digit numbers without `+55` or separators are ignored to avoid order IDs) or international E.164 starting with `+` followed by 10-15 digits (with optional space/hyphen separators). | Covers real BR and international phone formats while avoiding false positives on bare numeric IDs or timestamps. | y - Q6 delegated |
| `pii_policy` case normalization & empty string | Trim and lowercase `DEFAULT_PII_POLICY` and `pii_policy` JSON input; accept only `off`, `block`, or `redact`. Reject non-null `""` or any other string with startup error / HTTP `400 invalid_request`. | Matches `LOG_LEVEL` handling in `internal/config` while rejecting accidental blank overrides. | y - Q6 delegated |
| Deterministic category ordering & `X-Gateway-PII-*` emission | Sort detected category names alphabetically (`cnpj`, `cpf`, `credit_card`, `email`, `phone`) in `422` messages and `pii_types` logs. Emit `X-Gateway-PII-Action` (`off`, `none`, `blocked`, `redacted`) and `X-Gateway-PII-Count` on every request that passes `403` (omitted on `401`/`400`/`413`/`403`). | Keeps headers, logs, and error responses deterministic and avoids running or reporting guardrail output on rejected pre-auth/invalid requests. | y - Q6 delegated |
| `redact` when no PII is matched | Emit `X-Gateway-PII-Action: none` and `X-Gateway-PII-Count: 0`, and forward messages unchanged. Same when `block` finds no PII. | Distinguishes "inspected and clean" (`none`) from "guardrail disabled" (`off`) and "actually modified" (`redacted`). | y - Q6 delegated |

**Open questions:** none - all resolved or logged above.

## Answers

- Q1 (Scope and global default): "recomendacoes" (accepted: nullable `pii_policy` column on `api_keys` via migration `004` exposed on `POST /admin/keys`, `GET /admin/keys`, `POST /admin/keys/{id}/revoke`, with `DEFAULT_PII_POLICY` global fallback defaulting to `off`) - criteria PII-01, PII-02, PII-03, PII-04, PII-05
- Q2 (Pipeline order and zero charge on `422`): "recomendacoes" (accepted: run guardrail after `403 model_not_allowed` and before rate limit and budget; `422` consumes no RPM/TPM or budget; `redact` runs before `EstimatePromptTokens`) - criteria PII-10, PII-12
- Q3 (Detection rules and inspected roles): "recomendacoes" (accepted: inspect `system`, `user`, `assistant` messages for CPF mod-11, CNPJ mod-11, credit card Luhn, email, and phone) - criteria PII-06, PII-07, PII-08
- Q4 (`block` `422` contract, one-way `redact`, headers, and logs): "recomendacoes" (accepted: HTTP `422 invalid_request_error` / `pii_detected` listing only categories; deterministic one-way `[TYPE_N]` placeholders; `X-Gateway-PII-Action` and `X-Gateway-PII-Count` headers; `slog` fields `pii_action`, `pii_count`, `pii_types` with zero raw PII) - criteria PII-09, PII-11, PII-13, PII-14
- Q5 (Must never invariants N1-N4): "recomendacoes" (accepted all 4 invariants without changes) - criteria PII-06, PII-07, PII-09, PII-10, PII-11, PII-13, PII-14
- Q6 (Spec approval and defaults A1-A6): "pode seguir" - Assumptions, criteria PII-01, PII-03, PII-04, PII-07, PII-08, PII-09, PII-11, PII-12, PII-13

## User Stories

### P1: Policy Configuration & Persistence ⭐ MVP

**User Story**: As a platform operator, I want to configure `pii_policy` (`off`, `block`, `redact`) per API key with a safe global env fallback so that tenants can opt into blocking or redaction without breaking existing keys.

**Why P1**: Provides the config, migration, and Admin API surface required before enforcing the guardrail on chat requests.

**Acceptance Criteria**:

1. **PII-01** WHEN `DEFAULT_PII_POLICY` is unset or blank THEN the system SHALL default it to `off`, and WHEN set to `off`, `block`, or `redact` (case-insensitive, trimmed) THEN the system SHALL load the canonical lowercase policy; IF `DEFAULT_PII_POLICY` is any other value THEN the system SHALL fail startup with an error naming `DEFAULT_PII_POLICY`.
2. **PII-02** WHEN database migrations run at startup THEN the system SHALL apply `004_add_api_key_pii_policy.sql` adding nullable `api_keys.pii_policy TEXT CHECK (pii_policy IS NULL OR pii_policy IN ('off', 'block', 'redact'))`, preserving existing `api_keys` rows with `NULL`.
3. **PII-03** WHEN `POST /admin/keys` receives a valid optional `pii_policy` (`off`, `block`, or `redact`, case-insensitive trimmed) or omits it / passes `null` THEN the system SHALL persist the canonical lowercase value (or `NULL`) and return `pii_policy` on `POST /admin/keys`, `GET /admin/keys`, and `POST /admin/keys/{id}/revoke`.
4. **PII-04** IF `POST /admin/keys` receives a non-null `pii_policy` that is blank or not one of `off`, `block`, `redact` THEN the system SHALL reject the request with HTTP `400`, `type: "invalid_request_error"`, and `code: "invalid_request"`.
5. **PII-05** WHEN resolving the effective PII policy for an authenticated API key THEN the system SHALL use the key's `pii_policy` if non-nil, otherwise `DEFAULT_PII_POLICY`.

**Independent Test**: Run `config` tests for default/valid/invalid `DEFAULT_PII_POLICY`; run `store` migration tests checking `api_keys.pii_policy` column and `CHECK` constraint; run `handler` admin tests for create/list/revoke with valid, omitted, null, blank, and invalid `pii_policy`.

---

### P1: Structured PII Detection & Algorithmic Validation ⭐ MVP

**User Story**: As a gateway operator, I want a deterministic, stdlib-only detector covering CPF, CNPJ, email, phone, and credit card numbers with check-digit validation so that real PII is caught accurately without noisy false positives.

**Why P1**: Core detection accuracy backing invariants `N1` and `N4`.

**Acceptance Criteria**:

1. **PII-06** WHEN inspecting text containing a formatted (`000.000.000-00` / `00.000.000/0000-00`) or non-digit-bounded unformatted 11-digit CPF or 14-digit CNPJ THEN the system SHALL detect it as `cpf` or `cnpj` only when its mod-11 check digits are valid and not all digits are identical, and SHALL ignore sequences with invalid check digits or repeated digits.
2. **PII-07** WHEN inspecting text containing a non-digit-bounded 13-to-19-digit sequence (with optional single space or hyphen separators) THEN the system SHALL detect it as `credit_card` only when it passes the Luhn checksum and not all digits are identical, and SHALL ignore sequences failing Luhn or composed of identical digits; and WHEN inspecting emails (`local@domain.tld`) or valid Brazilian/E.164 phone numbers (with non-digit boundaries and `+` or separator delimiters) THEN the system SHALL detect them as `email` or `phone` while ignoring bare unformatted numeric IDs without `+55` or separators.
3. **PII-08** WHEN overlapping candidate patterns exist within a single message THEN the system SHALL resolve non-overlapping matches by specificity/longest-match priority (formatted CNPJ/CPF and email, credit card, unformatted CNPJ, unformatted CPF, phone) so a single value is counted and redacted exactly once under its most specific category.

**Independent Test**: Run unit tests in `internal/pii` covering valid/invalid CPF, valid/invalid CNPJ, repeated digits, valid/invalid Luhn cards (13-19 digits, spaced/hyphenated/bare), emails, BR/E.164 phones, bare numeric IDs, and overlap precedence (16-digit card not sliced as CPF, 14-digit CNPJ not sliced as CPF, valid 11-digit CPF vs 11-digit BR mobile).

---

### P1: Pre-Flight Enforcement, One-Way Redaction & Safe Observability ⭐ MVP

**User Story**: As a gateway operator, I want `POST /v1/chat/completions` to enforce `off`, `block`, and `redact` across all message roles before rate limiting, budgeting, or upstream calls while emitting safe headers and logs with zero raw PII.

**Why P1**: Wires the guardrail into the live proxy hot path and guarantees invariants `N1`, `N2`, and `N3`.

**Acceptance Criteria**:

1. **PII-09** WHEN an authenticated, valid, model-allowed `POST /v1/chat/completions` request has effective policy `block` and contains one or more PII matches in any `system`, `user`, or `assistant` message THEN the system SHALL return HTTP `422` with `{"error": {"type": "invalid_request_error", "code": "pii_detected", "message": "request blocked by pii guardrail: detected <sorted comma-separated categories>"}}`, headers `X-Gateway-PII-Action: blocked` and `X-Gateway-PII-Count: <total>`, and zero raw PII in the response.
2. **PII-10** IF a `POST /v1/chat/completions` request is blocked with HTTP `422 pii_detected` THEN the system SHALL NOT call the rate limiter, budget enforcer, upstream provider, fallback chain, or circuit breaker.
3. **PII-11** WHEN an authenticated, valid, model-allowed `POST /v1/chat/completions` request has effective policy `redact` and contains one or more PII matches across `messages` THEN the system SHALL replace each match with `[<UPPER_TYPE>_<INDEX>]` (1-based per category, deduplicated by normalized value across all messages in first-appearance order), forward only the redacted messages to the upstream provider without mutating the response body, and set `X-Gateway-PII-Action: redacted` and `X-Gateway-PII-Count: <total>`.
4. **PII-12** WHEN `redact` modifies a request THEN the system SHALL compute rate-limit and budget prompt token estimates from the redacted messages, and WHEN a request with effective policy `block` or `redact` matches zero PII (or effective policy is `off`) THEN the system SHALL forward messages unchanged with `X-Gateway-PII-Count: 0` and `X-Gateway-PII-Action: none` (for `block`/`redact`) or `off` (for `off`), and SHALL omit `X-Gateway-PII-*` headers on requests rejected earlier (`401`, `400`, `413`, `403`).
5. **PII-13** WHEN a request is evaluated by the PII guardrail THEN the system SHALL emit structured `slog` attributes `pii_action`, `pii_count`, and (when `pii_count > 0`) alphabetically sorted `pii_types`, and SHALL log `422` blocks at `WARN` level without logging raw PII values or message content.
6. **PII-14** The system SHALL never write raw PII values or message content into HTTP response headers, `422` error envelopes, or structured logs for any `pii_policy` outcome (`off`, `none`, `blocked`, `redacted`).

**Independent Test**: Run `handler` tests verifying `off`, `block` (clean & blocked `422` across `system`/`user`/`assistant` roles), `redact` (verifying upstream receives placeholders only, duplicate values reuse index, response unchanged, `EstimatePromptTokens` reflects redacted length), zero calls to rate limiter/budget/upstream/breaker on `422`, header omission on `401`/`400`/`413`/`403`, and `slog` buffer assertions proving zero raw PII appears in logs/headers/errors.

---

## Sources

- [`README.md`](../../../README.md) - Phase 2 roadmap ("Pre-flight PII guardrail (`off`, `block`, `redact`)") and Core Capabilities description.
- [`AGENTS.md`](../../../AGENTS.md) - Non-negotiable rule: "Audit/telemetry logs must never store raw PII" and stdlib-first Go convention.
- [`docs/specs/007-atomic-budget/spec.md`](../007-atomic-budget/spec.md) - Precedent for nullable per-key governance column, env fallback, migration, and handler pipeline pattern.
