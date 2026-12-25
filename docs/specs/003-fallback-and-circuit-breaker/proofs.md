# 003-fallback-and-circuit-breaker proofs

**HEAD**: 508c188
**Tree**: clean
**Shell**: C:/Program Files/Git\bin\bash.exe -o pipefail
**Result**: 21 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
| FB-01 | `run all` | pass |
| FB-02 | `run all` | pass |
| FB-03 | `run all` | pass |
| FB-04 | `run all` | pass |
| FB-05 | `run all` | pass |
| FB-06 | `run all` | pass |
| FB-07 | `run all` | pass |
| FB-08 | `run all` | pass |
| CB-01 | `run all` | pass |
| CB-02 | `run all` | pass |
| CB-03 | `run all` | pass |
| CB-04 | `run all` | pass |
| CB-05 | `run all` | pass |
| CB-06 | `run all` | pass |
| CB-07 | `run all` | pass |
| CB-08 | `run all` | pass |
| CB-09 | `run all` | pass |
| CB-10 | `run all` | pass |
| OBS-01 | `run all` | pass |
| OBS-02 | `run all` | pass |
| Build | `cd app/backend && test -z "$(gofmt -l .)" && go vet ./... && (command -v gcc >/dev/null 2>&1 && go test -race ` | pass |

## Output

`Run all` - exit 0

```
=== RUN   TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/half-open_max_probes_not_1
=== RUN   TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/probe_lease_not_greater_than_attempt_timeout
--- PASS: TestFallbackAndBreakerConfig (0.00s)
    --- PASS: TestFallbackAndBreakerConfig/FB-08_loads_defaults_and_custom_per-target_overrides (0.00s)
    --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/empty_chain_segment (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/invalid_target_characters (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/duplicate_target_name (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/zero_attempt_timeout (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/zero_failure_threshold (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/zero_cooldown (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/half-open_max_probes_not_1 (0.00s)
        --- PASS: TestFallbackAndBreakerConfig/FB-08_rejects_invalid_fallback_and_circuit_breaker_configuration/probe_lease_not_greater_than_attempt_timeout (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/config	(cached)
```
