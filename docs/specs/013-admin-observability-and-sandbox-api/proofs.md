# Admin Observability & Sandbox API Proofs

## Automated Verification Evidence

All commands executed locally in `/workspace/tokengate` on branch `feat/admin-observability-and-sandbox-api`:

- `python3 .agents/skills/tlc-spec-driven/scripts/validate_spec.py docs/specs/013-admin-observability-and-sandbox-api/spec.md` -> `0 error(s), 0 warning(s)`
- `gofmt -l .` (in `app/backend/`) -> empty output (clean)
- `go vet ./...` (in `app/backend/`) -> exit 0
- `go test -race -count=1 ./...` (in `app/backend/`) -> all 13 test packages pass with race detector enabled
- `go build ./...` (in `app/backend/`) -> exit 0

## Acceptance Criteria Traceability

| Criterion | Test(s) |
| --- | --- |
| OBS-01 | `TestOBS01AdminAuthAndMetricsOverview`, `TestResolveOverviewQuery`, `TestMemoryReaderOverviewAndListLogs`, `TestOBS01ObservabilityIndexesMigration` |
| OBS-02 | `TestOBS02AdminLogsFiltersPaginationAndNoRawPII`, `TestBuildLogsWhereParameterized` |
| OBS-03 | `TestOBS03AdminRoutesLiveBreakerAndZeroSecretLeak`, `TestRedisBreakerInspectStates` |
| SBX-01 | `TestSBX01To04SandboxIsolationRateLimitFaultsPIIAndSSE`, `TestCORSAndSandboxConfig` |
| SBX-02 | `TestSBX01To04SandboxIsolationRateLimitFaultsPIIAndSSE`, `TestMemoryBreakerLifecycleAndReset` |
| SBX-03 | `TestSBX01To04SandboxIsolationRateLimitFaultsPIIAndSSE` |
| SBX-04 | `TestSBX01To04SandboxIsolationRateLimitFaultsPIIAndSSE` |
| CORS-01 | `TestCORS01Middleware`, `TestCORSAndSandboxConfig` |
