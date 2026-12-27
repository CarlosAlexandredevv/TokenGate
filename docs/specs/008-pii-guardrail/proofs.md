# 008-pii-guardrail proofs

**HEAD**: 88a0a14
**Tree**: clean
**Shell**: C:/Program Files/Git\bin\bash.exe -o pipefail
**Result**: 15 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
| PII-01 | `run pii` | pass |
| PII-02 | `run store` | pass |
| PII-03 | `run handler` | pass |
| PII-04 | `run handler` | pass |
| PII-05 | `run pii` | pass |
| PII-06 | `run pii` | pass |
| PII-07 | `run pii` | pass |
| PII-08 | `run pii` | pass |
| PII-09 | `run handler` | pass |
| PII-10 | `run handler` | pass |
| PII-11 | `run handler` | pass |
| PII-12 | `run handler` | pass |
| PII-13 | `run handler` | pass |
| PII-14 | `run handler` | pass |
| Build | `cd app/backend && go vet ./... && go test -v ./... && go build ./...` | pass |

## Output

`Run pii` - exit 0

```
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/br_landline_hyphen_only (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/br_+55_parens (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/e164_trailing_digits (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/bare_11-digit_order_id (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/bare_10-digit_order_id (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/adjacent_phones (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/repeated_br_hyphen (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/repeated_br_parens (0.00s)
        --- PASS: TestPII07CreditCardEmailAndPhone/PII-07_detects_emails_and_BR/E.164_phones_while_ignoring_bare_numeric_IDs/repeated_e164 (0.00s)
=== RUN   TestPII08OverlapResolution
=== RUN   TestPII08OverlapResolution/PII-08_resolves_overlapping_matches_once_by_specificity_priority
--- PASS: TestPII08OverlapResolution (0.00s)
    --- PASS: TestPII08OverlapResolution/PII-08_resolves_overlapping_matches_once_by_specificity_priority (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/pii	(cached)
```

`Run config` - exit 0

```
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_MONTHLY_BUDGET_MICRO_USD=9000000000001 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M=1.5 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M=-1 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M=1000000001 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=nope (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=-5 (0.00s)
        --- PASS: TestBudgetDefaultsConfig/BUD-01_rejects_non-integer,_negative,_and_out-of-bounds_budget/price_env_vars/DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M=1000000001 (0.00s)
=== RUN   TestPII01DefaultPIIPolicyConfig
=== RUN   TestPII01DefaultPIIPolicyConfig/PII-01_defaults_DEFAULT_PII_POLICY_to_off_and_normalizes_valid_values
=== RUN   TestPII01DefaultPIIPolicyConfig/PII-01_fails_startup_with_env_var_name_for_invalid_DEFAULT_PII_POLICY
--- PASS: TestPII01DefaultPIIPolicyConfig (0.00s)
    --- PASS: TestPII01DefaultPIIPolicyConfig/PII-01_defaults_DEFAULT_PII_POLICY_to_off_and_normalizes_valid_values (0.00s)
    --- PASS: TestPII01DefaultPIIPolicyConfig/PII-01_fails_startup_with_env_var_name_for_invalid_DEFAULT_PII_POLICY (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/config	(cached)
```

`Run store` - exit 0

```
    --- PASS: TestCFG01StoreOpenRedactsURLAndFailsOnUnreachableDB/CFG-01_embedded_migrations_load_sorted_sql_files (0.00s)
=== RUN   TestRL02RateLimitMigration
=== RUN   TestRL02RateLimitMigration/RL-02_embeds_002_add_api_key_rate_limits.sql_adding_nullable_positive_integer_columns
--- PASS: TestRL02RateLimitMigration (0.00s)
    --- PASS: TestRL02RateLimitMigration/RL-02_embeds_002_add_api_key_rate_limits.sql_adding_nullable_positive_integer_columns (0.00s)
=== RUN   TestBUD02AtomicBudgetMigration
=== RUN   TestBUD02AtomicBudgetMigration/BUD-02_embeds_003_add_atomic_budget.sql_with_budget_column,_seeded_model_pricing,_and_budget_usage
--- PASS: TestBUD02AtomicBudgetMigration (0.00s)
    --- PASS: TestBUD02AtomicBudgetMigration/BUD-02_embeds_003_add_atomic_budget.sql_with_budget_column,_seeded_model_pricing,_and_budget_usage (0.00s)
=== RUN   TestPII02PIIPolicyMigration
=== RUN   TestPII02PIIPolicyMigration/PII-02_embeds_004_add_api_key_pii_policy.sql_adding_nullable_pii_policy_check_column
--- PASS: TestPII02PIIPolicyMigration (0.00s)
    --- PASS: TestPII02PIIPolicyMigration/PII-02_embeds_004_add_api_key_pii_policy.sql_adding_nullable_pii_policy_check_column (0.00s)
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
=== RUN   TestPII03RecordPIIPolicyJSON
--- PASS: TestPII03RecordPIIPolicyJSON (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/apikey	(cached)
```

`Run handler` - exit 0

```
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-12_reconciles_positive_usage_and_retains_estimate_when_upstream_omits_usage
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-13_refunds_TPM_on_upstream_error_and_client_cancel_while_retaining_RPM
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_fails_open_on_Redis_error_without_X-RateLimit_headers_and_logs_safely
redis: 2026/12/27 00:38:32 pool.go:914: redis: connection pool: failed to dial after 5 attempts: dial tcp 127.0.0.1:59395: connectex: Nenhuma conexão pôde ser feita porque a máquina de destino as recusou ativamente.
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_arbitrary_Allow_error_fails_open_instead_of_emitting_malformed_429
=== RUN   TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-15_reconciliation_error_logs_without_altering_HTTP_response
--- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience (0.41s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-12_reconciles_positive_usage_and_retains_estimate_when_upstream_omits_usage (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-13_refunds_TPM_on_upstream_error_and_client_cancel_while_retaining_RPM (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_fails_open_on_Redis_error_without_X-RateLimit_headers_and_logs_safely (0.40s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-14_arbitrary_Allow_error_fails_open_instead_of_emitting_malformed_429 (0.00s)
    --- PASS: TestRL12RL13RL14RL15HandlerReconcileAndResilience/RL-15_reconciliation_error_logs_without_altering_HTTP_response (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/handler	1.477s
```

`Run gateway` - exit 0

```
=== RUN   TestBuildProvidersAndMixedChain
=== RUN   TestBuildProvidersAndMixedChain/WIRE-01_preserves_chain_order_and_falls_back_on_upstream_401_while_keeping_client_400_non-retryable
=== RUN   TestBuildProvidersAndMixedChain/OBS-01_omits_provider_secret,_prompt,_completion,_and_raw_upstream_body_from_gateway_logs
--- PASS: TestBuildProvidersAndMixedChain (0.02s)
    --- PASS: TestBuildProvidersAndMixedChain/WIRE-01_preserves_chain_order_and_falls_back_on_upstream_401_while_keeping_client_400_non-retryable (0.00s)
    --- PASS: TestBuildProvidersAndMixedChain/OBS-01_omits_provider_secret,_prompt,_completion,_and_raw_upstream_body_from_gateway_logs (0.02s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/cmd/gateway	0.182s
```
