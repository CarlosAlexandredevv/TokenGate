# 008-pii-guardrail verification

verified_sha: 38ff70d0d21be78f5293a155c49a7eedbadd5387
fix_pass_sha: 88a0a14c2f31c550e9d024fbfbf65d76f25698f2
**Verdict**: FAIL
**Proofs**: `proofs.md` at 38ff70d
**Verifier**: independent sub-agent (author != verifier)

## Findings

| Finding | Probe | Fix | Closed |
| --- | --- | --- | --- |
| All-identical repeated-digit sequences trigger false-positive `phone` detections, violating N4 (e.g. `5555-5555-5555-5555` returns `422 pii_detected` under `block` and `[PHONE_1]-5555` under `redact`) | `pii.Evaluate` (`redact`) matched `"5555-5555-5555-5555"` -> `[PHONE_1]-5555`, `"5555 5555 5555 5555"` -> `[PHONE_1] 5555`, `"(55) 5555-5555"` / `"(22) 2222-2222"` / `"(33) 3333-3333"` / `"(44) 4444-4444"` / `"55 55 5555-5555"` / `"+5555555555555"` / `"+111111111111"` -> `[PHONE_1]`; `POST /v1/chat/completions` (`block`) on `"ref 5555-5555-5555-5555"` returned HTTP `422` `pii_detected` (`detected phone`), `X-Gateway-PII-Action: blocked`, `X-Gateway-PII-Count: 1` | Reject `reBRPhone` and `reE164Run` candidates when `allSameDigit(digits)` is true in `app/backend/internal/pii/pii.go` (matching `validCPF`, `validCNPJ`, and `validLuhn`) | `88a0a14` |
| Valid Luhn 13-19 digit credit card sequences containing a space/hyphen-separated group longer than 8 digits are completely missed and forwarded raw to upstream under both `block` and `redact`, violating N1 and PII-07 | `pii.Evaluate` (`redact`) returned `action=none count=0` for `"411111111111-1111"` (12+4), `"4111 111111111111"` (4+12), `"411111-1111111111"` (6+10), and `"4111-111111111-111"` (4+9+3); `POST /v1/chat/completions` with `"card 411111111111-1111"` returned HTTP `200`, `X-Gateway-PII-Action: none`, `X-Gateway-PII-Count: 0`, and forwarded raw `"card 411111111111-1111"` to upstream under both `block` and `redact` | Remove the undocumented `if j > i && maxGroupLen > 8 { break }` guard in `app/backend/internal/pii/pii.go:222` (if guarding against `year-cpf` collisions such as `2026-52998224725`, skip only when an inner group itself is a valid CPF/CNPJ rather than rejecting all groups > 8 digits), or update `spec.md` if a group-length bound is intended | `88a0a14` |

## Notes

- Verified passing paths via probes against `38ff70d`:
  - `config.LoadFrom`: `""` / `"   "` default to `"off"`, `"OFF"` / `" ReDaCt "` normalize canonically, `"mask"` fails with error naming `DEFAULT_PII_POLICY`.
  - Admin API (`POST /admin/keys`, `GET /admin/keys`, `POST /admin/keys/{id}/revoke`): omitted/`null` return `pii_policy: null`; `" ReDaCt "` persists `"redact"`; `""`, `"   "`, and `"mask"` return `400 invalid_request_error` / `invalid_request`.
  - Migration `004_add_api_key_pii_policy.sql` and all 5 SQL statements plus `scanRecord` in `app/backend/internal/apikey/postgres.go` consistently include nullable `pii_policy`.
  - Pipeline ordering & header omission: `401`, `400`, `413`, and `403` omit `X-Gateway-PII-Action` / `X-Gateway-PII-Count` and emit no `pii_*` log fields.
  - `422 pii_detected` on `assistant` role returned the exact error envelope, sorted categories (`cpf, email`), `WARN` log, and zero calls to rate limiter, budget enforcer, or provider. Corrupt/unknown non-empty key policy (`"corrupt"`) failed closed as `block` (`422`). Key override `"off"` correctly beat `WithDefaultPIIPolicy("block")`.
  - `redact` deduplicated formatted/unformatted CPF, mixed-case email, and `+55` phone across `system`/`user`/`assistant` without mutating the caller's input slice; reduced token/cost estimates (`origEst=200` -> `usedEst=55`, `usedCost=55`); preserved provider response body unmodified (`"ok [CPF_1]"`).
  - Post-PII error/rejection paths (`429`, `402`, `503` budget reserve error, and `limiter.Allow` fail-open `200`) retained `X-Gateway-PII-*` headers and emitted `pii_action`/`pii_count`/`pii_types` with zero raw PII in logs (only the intermediate `logRateLimitError` on `limiter.Allow` error omits `pii_*`, while the terminal `chat completion handled` log includes them).
- Sliding-window ambiguity: `"1004 4111 1111 1111 1111"` (4-digit prefix + valid 16-digit card where `1004 4111 1111 1111` also passes Luhn) matched the earlier 16-digit window, producing `"[CREDIT_CARD_1] 1111"`. Inherent to Luhn-only scanning without BIN rules; `block` still rejects it and `redact` still masks the first 12 digits.
- Priority overlaps behaved as specified in `spec.md`: bare 14-digit CNPJ passing Luhn (`"11222333003520"`) and unprefixed 13-digit BR phone passing Luhn (`"55 11 91004-4321"`) were classified as `credit_card`; formatted CNPJ passing Luhn (`"11.222.333/0035-20"`) stayed `cnpj`; `"+55 52998224725"` redacted as `"+55 [CPF_1]"`; `"+1 555 123 4567 12345"` (16 digits passing Luhn) classified as `credit_card`.
- Narrow format exclusions match `spec.md` assumptions verbatim: `"+1 (555) 123-4567"` (E.164 with parens), `"011 98765-4321"` (BR trunk prefix `0`), `"(11) 9876-5432"` (legacy 8-digit BR mobile), and bare 10/11/13-digit phones (`"11987654321"`, `"1123456789"`, `"5511987654321"`) are ignored.
- `"email@example.com123"` matched `"email@example.com"` (leaving `"123"`) and `"foo@bar..com"` matched as `email`.
- `"+55 11 98765-4321 99"` (15 digits after `+`) matched as a single E.164 phone number (`[PHONE_1]`), swallowing `" 99"` per the 10-15 digit E.164 window rule.
- `cc_leading_plus_13` (`"+4000000000006"`) was classified as `phone` per the `+` + `<= 15` digits guard, while `"+4111-1111-1111-1111"` (16 digits) remained `credit_card`.
