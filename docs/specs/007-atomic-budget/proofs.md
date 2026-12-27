# 007-atomic-budget proofs

**HEAD**: f19dde3
**Tree**: clean
**Shell**: C:/Program Files/Git\bin\bash.exe -o pipefail
**Result**: 17 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
| BUD-01 | `run config` | pass |
| BUD-02 | `run store` | pass |
| BUD-03 | `run handler` | pass |
| BUD-04 | `run handler` | pass |
| BUD-05 | `run budget` | pass |
| BUD-06 | `run budget` | pass |
| BUD-07 | `run budget` | pass |
| BUD-08 | `run budget` | pass |
| BUD-09 | `run handler` | pass |
| BUD-10 | `run handler` | pass |
| BUD-11 | `run budget` | pass |
| BUD-12 | `run budget` | pass |
| BUD-13 | `run budget` | pass |
| BUD-14 | `run budget` | pass |
| BUD-15 | `run handler` | pass |
| BUD-16 | `run budget` | pass |
| Build | `cd app/backend && go vet ./... && go test -v ./... && go build ./...` | pass |

## Output

`Run config` - exit 0

```
=== RUN   TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=1000000001
--- PASS: TestBudgetDefaultsConfig (0.00s)
    --- PASS: TestBudgetDefaultsConfig/BUD-01_defaults_budget_to_0_and_input/output_prices_to_1000000/3000000 (0.00s)
    --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_MONTHLY_BUDGET_MICRO_USD=abc (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_MONTHLY_BUDGET_MICRO_USD=-1 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_MONTHLY_BUDGET_MICRO_USD=9000000000001 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M=1.5 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M=-1 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M=1000000001 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=nope (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=-5 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=1000000001 (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/config	(cached)
```

`Run store` - exit 0

```
=== RUN   TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_embedded_migrations_load_sorted_sql_files
--- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB (0.06s)
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_invalid_DATABASE_URL_error_never_leaks_secret (0.00s)
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_unreachable_PostgreSQL_fails_Open_cleanly_without_leaking_URL (0.06s)
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_embedded_migrations_load_sorted_sql_files (0.00s)
=== RUN   TestRL02RateLimitMigration
=== RUN   TestRL02RateLimitMigration/RL-02_embeds_002_add_api_key_rate_limits.sql_adding_nullable_positive_integer_columns
--- PASS: TestRL02RateLimitMigration (0.00s)
    --- PASS: TestRL02RateLimitMigration/RL-02_embeds_002_add_api_key_rate_limits.sql_adding_nullable_positive_integer_columns (0.00s)
=== RUN   TestBUD02AtomicBudgetMigration
=== RUN   TestBUD02AtomicBudgetMigration/BUD-02_embeds_003_add_atomic_budget.sql_with_budget_column,_seeded_model_pricing,_and_budget_usage
--- PASS: TestBUD02AtomicBudgetMigration (0.00s)
    --- PASS: TestBUD02AtomicBudgetMigration/BUD-02_embeds_003_add_atomic_budget.sql_with_budget_column,_seeded_model_pricing,_and_budget_usage (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/store	(cached)
```

`Run apikey` - exit 0

```
=== RUN   TestAPIKeyGenerationAndHashing
--- PASS: TestAPIKeyGenerationAndHashing (0.00s)
=== RUN   TestNormalizeAndAllowsModel
--- PASS: TestNormalizeAndAllowsModel (0.00s)
=== RUN   TestConstantTimeMatch
--- PASS: TestConstantTimeMatch (0.00s)
=== RUN   TestRL03RecordRateLimitJSON
--- PASS: TestRL03RecordRateLimitJSON (0.00s)
=== RUN   TestBUD03RecordBudgetJSON
--- PASS: TestBUD03RecordBudgetJSON (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/apikey	(cached)
```

`Run budget` - exit 0

```
=== RUN   TestBUD12RefundAndEpochGuard
=== RUN   TestBUD12RefundAndEpochGuard/BUD-12_refunds_reservation_in_Redis_without_writing_PostgreSQL_and_ignores_mismatched_epoch
--- PASS: TestBUD12RefundAndEpochGuard (0.01s)
    --- PASS: TestBUD12RefundAndEpochGuard/BUD-12_refunds_reservation_in_Redis_without_writing_PostgreSQL_and_ignores_mismatched_epoch (0.01s)
=== RUN   TestBUD13SoftLimitSingleShot
=== RUN   TestBUD13SoftLimitSingleShot/BUD-13_fires_once_at_exact_80_percent_under_concurrency,_persists_alerted_at,_and_resets_on_refunded_reserve
--- PASS: TestBUD13SoftLimitSingleShot (0.02s)
    --- PASS: TestBUD13SoftLimitSingleShot/BUD-13_fires_once_at_exact_80_percent_under_concurrency,_persists_alerted_at,_and_resets_on_refunded_reserve (0.02s)
=== RUN   TestBUD16ReconcileErrorsJoined
=== RUN   TestBUD16ReconcileErrorsJoined/BUD-16_joins_Redis_and_PostgreSQL_errors_and_still_preserves_SoftLimitTriggered
redis: 2026/12/26 23:43:05 pool.go:914: redis: connection pool: failed to dial after 5 attempts: dial tcp 127.0.0.1:60618: connectex: Nenhuma conexão pôde ser feita porque a máquina de destino as recusou ativamente.
--- PASS: TestBUD16ReconcileErrorsJoined (0.44s)
    --- PASS: TestBUD16ReconcileErrorsJoined/BUD-16_joins_Redis_and_PostgreSQL_errors_and_still_preserves_SoftLimitTriggered (0.44s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/budget	(cached)
```

`Run handler` - exit 0

```
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-12_reconciles_positive_usage_and_retains_estimate_when_upstream_omits_usage
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-13_refunds_TPM_on_upstream_error_and_client_cancel_while_retaining_RPM
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_fails_open_on_Redis_error_without_X-RateLimit_headers_and_logs_safely
redis: 2026/12/26 23:43:25 pool.go:914: redis: connection pool: failed to dial after 5 attempts: dial tcp 127.0.0.1:60668: connectex: Nenhuma conexão pôde ser feita porque a máquina de destino as recusou ativamente.
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_arbitrary_Allow_error_fails_open_instead_of_emitting_malformed_429
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-15_reconciliation_error_logs_without_altering_HTTP_response
--- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience (0.42s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-12_reconciles_positive_usage_and_retains_estimate_when_upstream_omits_usage (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-13_refunds_TPM_on_upstream_error_and_client_cancel_while_retaining_RPM (0.01s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_fails_open_on_Redis_error_without_X-RateLimit_headers_and_logs_safely (0.40s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_arbitrary_Allow_error_fails_open_instead_of_emitting_malformed_429 (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-15_reconciliation_error_logs_without_altering_HTTP_response (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/handler	1.664s
```

`Run gateway` - exit 0

```
=== RUN   TestBuildProvidersAndMixedChain
=== RUN   TestBuildProvidersAndMixedChain/WIRE-01_preserves_chain_order_and_falls_back_on_upstream_401_while_keeping_client_400_non-retryable
=== RUN   TestBuildProvidersAndMixedChain/OBS-01_omits_provider_secret,_prompt,_completion,_and_raw_upstream_body_from_gateway_logs
--- PASS: TestBuildProvidersAndMixedChain (0.03s)
    --- PASS: TestBuildProvidersAndMixedChain/WIRE-01_preserves_chain_order_and_falls_back_on_upstream_401_while_keeping_client_400_non-retryable (0.01s)
    --- PASS: TestBuildProvidersAndMixedChain/OBS-01_omits_provider_secret,_prompt,_completion,_and_raw_upstream_body_from_gateway_logs (0.03s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/cmd/gateway	0.229s
```
