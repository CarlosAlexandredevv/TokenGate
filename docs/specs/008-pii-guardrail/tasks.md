# Pre-Flight PII Guardrail Tasks

**Approved**: 2026-12-27 - user: "sim"
**Slice gate**: `cd app/backend && go test -v ./internal/pii ./internal/config ./internal/store ./internal/apikey ./internal/handler ./cmd/gateway`
**Run pii**: `cd app/backend && go test -v ./internal/pii`
**Run config**: `cd app/backend && go test -v ./internal/config`
**Run store**: `cd app/backend && go test -v ./internal/store`
**Run apikey**: `cd app/backend && go test -v ./internal/apikey`
**Run handler**: `cd app/backend && go test -v ./internal/handler`
**Run gateway**: `cd app/backend && go test -v ./cmd/gateway`
**Build**: `cd app/backend && go vet ./... && go test -v ./... && go build ./...`

## Slices

- [x] **S1** Policy parsing, config (`DEFAULT_PII_POLICY`), migration `004`, `api_keys.pii_policy` persistence, Admin API CRUD validation, and effective policy resolution - PII-01..05
  Where: `app/backend/internal/pii/pii.go`, `app/backend/internal/config/config.go`, `app/backend/internal/store/migrations/004_add_api_key_pii_policy.sql`, `app/backend/internal/apikey/apikey.go`, `app/backend/internal/apikey/postgres.go`, `app/backend/internal/handler/admin.go` (and corresponding `*_test.go`)
- [x] **S2** Stdlib structured PII detector (CPF/CNPJ mod-11, Luhn credit card windows, email, BR/E.164 phone windows, overlap resolution) - PII-06..08
  Where: `app/backend/internal/pii/pii.go`, `app/backend/internal/pii/pii_test.go`
- [x] **S3** Pre-flight `block` (`422`) and one-way `redact` (`[TYPE_N]`) enforcement in `POST /v1/chat/completions`, fail-closed unknown policy handling, headers, `slog` zero-PII attributes (including `reserve` `503`), and gateway wiring - PII-09..14
  Where: `app/backend/internal/pii/pii.go`, `app/backend/internal/handler/health.go`, `app/backend/internal/handler/chat.go`, `app/backend/cmd/gateway/main.go`, `app/backend/internal/handler/pii_test.go` (and `cmd/gateway` test)

## Handoff

The feature's live state, written as it happens - a compaction gives no warning.

**Settled mid-build:** none
**Dispatched:** Cold Plan Reviewer (`review.md` - returned 1 Blocker, 4 Majors; all 5 fixed in `design.md`); Verifier at `38ff70d` (returned - FAIL, 2 findings)
**Walked:** none
