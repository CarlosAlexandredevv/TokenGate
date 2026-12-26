# 004-virtual-api-keys proofs

**HEAD**: 45cff6b
**Tree**: clean
**Shell**: C:/Program Files/Git\bin\bash.exe -o pipefail
**Result**: 19 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
| CFG-01 | `run all` | pass |
| ADM-01 | `run all` | pass |
| ADM-02 | `run all` | pass |
| KEY-01 | `run all` | pass |
| KEY-02 | `run all` | pass |
| KEY-03 | `run all` | pass |
| KEY-04 | `run all` | pass |
| KEY-05 | `run all` | pass |
| KEY-06 | `run all` | pass |
| KEY-07 | `run all` | pass |
| KEY-08 | `run all` | pass |
| AUTH-01 | `run all` | pass |
| AUTH-02 | `run all` | pass |
| AUTH-03 | `run all` | pass |
| AUTH-04 | `run all` | pass |
| AUTH-05 | `run all` | pass |
| AUTH-06 | `run all` | pass |
| OBS-01 | `run all` | pass |
| Build | `cd app/backend && test -z "$(gofmt -l .)" && go vet ./... && (command -v gcc >/dev/null 2>&1 && go test -race ` | pass |

## Output

`Run all` - exit 0

```
    --- PASS: TestChatCompletionsFallbackHeaders/FB-07_handler_returns_last_upstream_error_when_all_attempts_fail (0.00s)
    --- PASS: TestChatCompletionsFallbackHeaders/FB-05_handler_logs_request_canceled_without_fallback (0.00s)
    --- PASS: TestChatCompletionsFallbackHeaders/OBS-02_handler_logs_fallback_count_and_skipped_open_count (0.00s)
    --- PASS: TestChatCompletionsFallbackHeaders/FB-06_handler_returns_503_all_providers_unavailable_when_all_targets_are_OPEN (0.00s)
    --- PASS: TestChatCompletionsFallbackHeaders/FB-07_upstream_context.Canceled_while_client_active_returns_502_not_empty_200 (0.00s)
=== RUN   TestHealthzGET
--- PASS: TestHealthzGET (0.00s)
=== RUN   TestHealthzMethodNotAllowed
--- PASS: TestHealthzMethodNotAllowed (0.00s)
=== RUN   TestAUTH06HealthzPublicWithoutAuthorization
=== RUN   TestAUTH06HealthzPublicWithoutAuthorization/AUTH-06_healthz_remains_public_without_authorization
--- PASS: TestAUTH06HealthzPublicWithoutAuthorization (0.00s)
    --- PASS: TestAUTH06HealthzPublicWithoutAuthorization/AUTH-06_healthz_remains_public_without_authorization (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/handler	(cached)
```
