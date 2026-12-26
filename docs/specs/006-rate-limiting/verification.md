# 006-rate-limiting verification

verified_sha: b5898551ad457c38e315efd959fb4c03ef55b9cf
**Verdict**: PASS
**Proofs**: `proofs.md` at b589855
**Verifier**: independent sub-agent (author != verifier)

## Findings

None - throwaway probe outside repo at `b589855` confirmed `config.LoadFrom` `MaxInt32`/invalid bounds, Redis Lua minute-boundary `ResetSeconds` and `MaxInt32+1` rejection, post-over-consumption TPM `429` without calling breaker, negative usage retaining pre-flight estimate, upstream `400` refunding TPM while keeping RPM, `POST /admin/keys` bounds (floats/strings/`0`/`-1`/`2147483647`/`2147483648`), UTF-8 byte-length prompt token estimation, and expired-window reconciliation no-op.

## Notes

- `ratelimit.NewRedisLimiter` accepts `0 < Config.KeyTTL < 1ms`; `.Milliseconds()` truncates it to `0`, causing `PEXPIRE key 0` to delete the newly created window hash immediately (observed with `KeyTTL=500us`). `cmd/gateway/main.go` passes `ratelimit.Config{}`, which defaults to `120s`, so production behavior is unaffected.
- `PostgresStore` queries (`Create`, `GetByHash`, `List` with/without `tenant_id`, `Revoke`) and `scanRecord` match `002_add_api_key_rate_limits.sql` column names/order statically; live PostgreSQL execution was not run during verification because `store_test.go` checks embedded SQL text and `admin_test.go` uses `memoryKeyStore`.
- `allowScript` declares `KEYS[1]` as `"rl:" + keyID` and constructs the suffixed key `prefix .. ":" .. windowID` inside Lua. This is atomic on standalone Redis (`AD-001`), though Redis Cluster would require passing the full key in `KEYS`.
- `go test -race` could not execute in this environment (`go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`).
