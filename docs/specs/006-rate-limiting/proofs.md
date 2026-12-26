# 006-rate-limiting proofs

**HEAD**: 04b4956
**Tree**: clean
**Shell**: C:/Program Files/Git\bin\bash.exe -o pipefail
**Result**: 17 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
| RL-01 | `run config` | pass |
| RL-02 | `run store` | pass |
| RL-03 | `run handler` | pass |
| RL-04 | `run handler` | pass |
| RL-05 | `run ratelimit` | pass |
| RL-06 | `run ratelimit` | pass |
| RL-07 | `run ratelimit` | pass |
| RL-08 | `run handler` | pass |
| RL-09 | `run handler` | pass |
| RL-10 | `run handler` | pass |
| RL-11 | `run ratelimit` | pass |
| RL-12 | `run ratelimit` | pass |
| RL-13 | `run ratelimit` | pass |
| RL-14 | `run ratelimit` | pass |
| RL-15 | `run handler` | pass |
| RL-16 | `run handler` | pass |
| Build | `cd app/backend && go vet ./... && go test -v ./... && go build ./...` | pass |

## Output

`Run config` - exit 0

```
=== RUN   TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_TPM_LIMIT=-100
=== RUN   TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_TPM_LIMIT=2147483648
--- PASS: TestRateLimitDefaultsConfig (0.00s)
    --- PASS: TestRateLimitDefaultsConfig/RL-01_defaults_DEFAULT_RPM_LIMIT_to_60_and_DEFAULT_TPM_LIMIT_to_100000 (0.00s)
    --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_RPM_LIMIT=abc (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_RPM_LIMIT=0 (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_RPM_LIMIT=-5 (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_RPM_LIMIT=2147483648 (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_TPM_LIMIT=1.5 (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_TPM_LIMIT=0 (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_TPM_LIMIT=-100 (0.00s)
        --- PASS: TestRateLimitDefaultsConfig/RL-01_rejects_non-integer,_non-positive,_and_>MaxInt32_rate_limit_env_vars/DEFAULT_TPM_LIMIT=2147483648 (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/config	(cached)
```

`Run store` - exit 0

```
=== RUN   TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB
=== RUN   TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_invalid_DATABASE_URL_error_never_leaks_secret
=== RUN   TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_unreachable_PostgreSQL_fails_Open_cleanly_without_leaking_URL
=== RUN   TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_embedded_migrations_load_sorted_sql_files
--- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB (0.01s)
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_invalid_DATABASE_URL_error_never_leaks_secret (0.00s)
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_unreachable_PostgreSQL_fails_Open_cleanly_without_leaking_URL (0.01s)
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_embedded_migrations_load_sorted_sql_files (0.00s)
=== RUN   TestRL02RateLimitMigration
=== RUN   TestRL02RateLimitMigration/RL-02_embeds_002_add_api_key_rate_limits.sql_adding_nullable_positive_integer_columns
--- PASS: TestRL02RateLimitMigration (0.00s)
    --- PASS: TestRL02RateLimitMigration/RL-02_embeds_002_add_api_key_rate_limits.sql_adding_nullable_positive_integer_columns (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/store	(cached)
```

`Run apikey` - exit 0

```
=== RUN   TestAPIKeyGenerationAndHashing
--- PASS: TestAPIKeyGenerationAndHashing (0.04s)
=== RUN   TestNormalizeAndAllowsModel
--- PASS: TestNormalizeAndAllowsModel (0.00s)
=== RUN   TestConstantTimeMatch
--- PASS: TestConstantTimeMatch (0.00s)
=== RUN   TestRL03RecordRateLimitJSON
--- PASS: TestRL03RecordRateLimitJSON (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/apikey	(cached)
```

`Run ratelimit` - exit 0

```
    --- PASS: TestRL12RL13RL14ReconcileRefundAndFailOpen/RL-12_reconciles_TPM_delta,_clamps_at_0,_and_ignores_expired_windows (0.01s)
    --- PASS: TestRL12RL13RL14ReconcileRefundAndFailOpen/RL-13_refunds_reserved_TPM_while_keeping_RPM_intact (0.00s)
    --- PASS: TestRL12RL13RL14ReconcileRefundAndFailOpen/RL-14_fails_open_on_Redis_error_and_Reconcile_validates_input_and_returns_error (0.82s)
=== RUN   TestRL05EffectiveLimits
=== RUN   TestRL05EffectiveLimits/RL-05_both_nil_fall_back_to_defaults
=== RUN   TestRL05EffectiveLimits/RL-05_rpm_override_only
=== RUN   TestRL05EffectiveLimits/RL-05_tpm_override_only
=== RUN   TestRL05EffectiveLimits/RL-05_both_overridden
--- PASS: TestRL05EffectiveLimits (0.00s)
    --- PASS: TestRL05EffectiveLimits/RL-05_both_nil_fall_back_to_defaults (0.00s)
    --- PASS: TestRL05EffectiveLimits/RL-05_rpm_override_only (0.00s)
    --- PASS: TestRL05EffectiveLimits/RL-05_tpm_override_only (0.00s)
    --- PASS: TestRL05EffectiveLimits/RL-05_both_overridden (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit	(cached)
```

`Run handler` - exit 0

```
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-12_reconciles_positive_usage_and_retains_estimate_when_upstream_omits_usage
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-13_refunds_TPM_on_upstream_error_and_client_cancel_while_retaining_RPM
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_fails_open_on_Redis_error_without_X-RateLimit_headers_and_logs_safely
redis: 2026/12/26 18:24:13 pool.go:914: redis: connection pool: failed to dial after 5 attempts: dial tcp 127.0.0.1:54418: connectex: Nenhuma conexão pôde ser feita porque a máquina de destino as recusou ativamente.
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_arbitrary_Allow_error_fails_open_instead_of_emitting_malformed_429
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-15_reconciliation_error_logs_without_altering_HTTP_response
--- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience (0.42s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-12_reconciles_positive_usage_and_retains_estimate_when_upstream_omits_usage (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-13_refunds_TPM_on_upstream_error_and_client_cancel_while_retaining_RPM (0.01s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_fails_open_on_Redis_error_without_X-RateLimit_headers_and_logs_safely (0.41s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_arbitrary_Allow_error_fails_open_instead_of_emitting_malformed_429 (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-15_reconciliation_error_logs_without_altering_HTTP_response (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/handler	(cached)
```

`Run gateway` - exit 0

```
=== RUN   TestBuildProvidersAndMixedChain
=== RUN   TestBuildProvidersAndMixedChain/WIRE-01_preserves_chain_order_and_falls_back_on_upstream_401_while_keeping_client_400_non-retryable
=== RUN   TestBuildProvidersAndMixedChain/OBS-01_omits_provider_secret,_prompt,_completion,_and_raw_upstream_body_from_gateway_logs
--- PASS: TestBuildProvidersAndMixedChain (0.03s)
    --- PASS: TestBuildProvidersAndMixedChain/WIRE-01_preserves_chain_order_and_falls_back_on_upstream_401_while_keeping_client_400_non-retryable (0.01s)
    --- PASS: TestBuildProvidersAndMixedChain/OBS-01_omits_provider_secret,_prompt,_completion,_and_raw_upstream_body_from_gateway_logs (0.02s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/cmd/gateway	(cached)
```
