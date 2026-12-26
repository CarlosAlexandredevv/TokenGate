# 004-virtual-api-keys verification

verified_sha: 61fb52c9ab9a3c31db6bf3f40b5c269e3a06d6d2
fix_pass_sha: 45cff6b596d269b686501df600e4e7dfccd44f40
**Verdict**: FAIL
**Proofs**: `proofs.md` at 61fb52c
**Verifier**: independent sub-agent (author != verifier)

## Findings

| Finding | Probe | Fix | Closed |
| --- | --- | --- | --- |
| `POST /admin/keys/{id}/revoke` logs unvalidated path segments verbatim into structured `slog` output: `requireAdminKey` passes raw `r.URL.Path` on `401` and `handleRevokeAPIKey` passes raw `id` as `key_id` on `404`/`503`, leaking `sk-gw-...` or `ADMIN_API_KEY` if a caller sends a secret in the `{id}` path segment (N1, OBS-01) | Throwaway probe against `61fb52c`: (1a) unauth `POST /admin/keys/sk-gw-SUPERSECRETKEYVALUE1234567890/revoke` -> `401`, log emitted `"route":"/admin/keys/sk-gw-SUPERSECRETKEYVALUE1234567890/revoke"`; (1b) auth `POST /admin/keys/sk-gw-SUPERSECRETKEYVALUE1234567890/revoke` -> `404`, log emitted `"key_id":"sk-gw-SUPERSECRETKEYVALUE1234567890"`; (1c) unauth `POST /admin/keys/test-admin-secret/revoke` -> `401`, log emitted `"route":"/admin/keys/test-admin-secret/revoke"` | In `requireAdminKey` (`app/backend/internal/handler/admin.go:28`), log a static route label (e.g. `r.Pattern` or a route argument matching the handlers) instead of `r.URL.Path`; in `handleRevokeAPIKey` (`admin.go:198,206,210`), pass `""` for `key_id` on error paths before a stored row is resolved (log `rec.ID` only on success) | 45cff6b |

## Notes

- `requireAPIKey` (`app/backend/internal/handler/auth.go:69`) checks `rec.Status == apikey.StatusRevoked` rather than `rec.Status != apikey.StatusActive`. Probe with `Status: "suspended"` returned `200` and called upstream (`upstream_calls=1`). Currently prevented by PostgreSQL's `CHECK (status IN ('active', 'revoked'))` constraint in `001_create_api_keys.sql`, so not a live bug on PG, but checking `!= StatusActive` would be strictly fail-closed for future statuses or alternate `Store` implementations.
- `requireAdminKey` / `requireAPIKey` read only the first `Authorization` header (`r.Header.Get("Authorization")`): probe with `[wrong, valid]` returned `401` and `[valid, wrong]` returned `200`. No auth bypass since the first header must carry a valid secret.
- `NormalizeAllowedModels` trims whitespace before checking the 128-byte limit, so `" " + 128*'m' + " "` (130 raw bytes, 128 trimmed bytes) returned `201`. Same trim-before-length behavior applies to `tenant_id` and `name`.
- `handleCreateAPIKey` accepts RFC3339 fractional seconds (`2026-12-26T12:00:00.500Z` -> `201`), which is valid RFC 3339 Section 5.6 and supported by Go's `time.Parse(time.RFC3339, ...)`.
- `store.Migrate` (`app/backend/internal/store/migrate.go:72`) calls `pg_advisory_unlock` with `context.Background()` (no timeout); if PostgreSQL hangs during unlock, `Migrate` could block indefinitely.
- `GET /admin/keys?tenant_id=%20` trims whitespace to `""` and returns all keys rather than filtering for `" "`.
- All other probed behaviors held: `KEY-02`/`KEY-08` bounds (`empty`, `null`, trailing JSON, `128`/`129` byte fields, `100`/`101` dup models, `expires_at == now` vs `+1s`, `1 MiB` exact vs `1 MiB + 1`), `ADM-01`/`ADM-02` (`HEAD /admin/keys` `401`, `GET /admin/keys/` `404`, empty `adminAPIKey` `401`, lowercase `bearer` `200`, extra token `401`, `GET` revoke `405`, `%20` revoke `400`), `AUTH-03`/`AUTH-04` (duplicate JSON key smuggling `403` with `0` upstream calls, case mismatch `403`, trimmed match `200`, wildcard+specific `200`, `1ns` before vs exact expiry boundary, chat `invalid_json` preserved), `KEY-01`/`KEY-03`/`KEY-04`/`KEY-06` secret omission and idempotent `revoked_at`, and `AUTH-05`/`KEY-07` `nil` store fail-closed `503`.
- Live PostgreSQL (`TEST_DATABASE_URL`) was not executed in this verification round (no PG DSN probed); `store.Open`, `store.Migrate`, and `apikey.PostgresStore` SQL were reviewed statically against `spec.md` and `## External behavior`.
