# 005-openai-compatible-provider proofs

**HEAD**: e46a246
**Tree**: clean
**Shell**: C:/Program Files/Git\bin\bash.exe -o pipefail
**Result**: 17 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
| OAI-01 | `run provider` | pass |
| OAI-02 | `run provider` | pass |
| OAI-03 | `run provider` | pass |
| OAI-04 | `run provider` | pass |
| OAI-05 | `run provider` | pass |
| OAI-06 | `run provider` | pass |
| OAI-07 | `run provider` | pass |
| OAI-08 | `run provider` | pass |
| OAI-09 | `run provider` | pass |
| OAI-10 | `run provider` | pass |
| OAI-11 | `run provider` | pass |
| CFG-01 | `run config` | pass |
| CFG-02 | `run config` | pass |
| CFG-03 | `run config` | pass |
| WIRE-01 | `run gateway` | pass |
| OBS-01 | `run gateway` | pass |
| Build | `cd app/backend && go build ./...` | pass |

## Output

`Run provider` - exit 0

```
    --- PASS: TestOpenAICompatible/OAI-02_decodes_200_ChatResponse_with_choices_and_usage (0.00s)
    --- PASS: TestOpenAICompatible/OAI-03_preserves_non-retryable_client_4xx_status_codes (0.00s)
    --- PASS: TestOpenAICompatible/OAI-04_maps_upstream_401_and_403_to_502_upstream_auth_error_without_leaking_key (0.00s)
    --- PASS: TestOpenAICompatible/OAI-05_maps_upstream_429_to_rate_limit_error_preserving_non-empty_code (0.00s)
    --- PASS: TestOpenAICompatible/OAI-06_maps_upstream_5xx_to_upstream_error_omitting_raw_body (0.00s)
    --- PASS: TestOpenAICompatible/OAI-07_never_leaks_api_key_in_constructor_or_echoed_4xx_errors (0.00s)
    --- PASS: TestOpenAICompatible/OAI-08_blocks_3xx_redirects_and_returns_502_upstream_redirect (0.00s)
    --- PASS: TestOpenAICompatible/OAI-09_rejects_oversized,_malformed_JSON,_and_zero-choice_200_responses (0.01s)
        --- PASS: TestOpenAICompatible/OAI-09_rejects_oversized,_malformed_JSON,_and_zero-choice_200_responses/oversized (0.00s)
        --- PASS: TestOpenAICompatible/OAI-09_rejects_oversized,_malformed_JSON,_and_zero-choice_200_responses/invalid_json (0.00s)
        --- PASS: TestOpenAICompatible/OAI-09_rejects_oversized,_malformed_JSON,_and_zero-choice_200_responses/zero_choices (0.00s)
    --- PASS: TestOpenAICompatible/OAI-10_aborts_on_context_cancel_and_deadline (2.00s)
    --- PASS: TestOpenAICompatible/OAI-11_sanitizes_and_truncates_4xx_JSON_error_messages_to_256_bytes (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/provider	(cached)
```

`Run config` - exit 0

```
=== RUN   TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/userinfo
=== RUN   TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/query
=== RUN   TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/fragment
=== RUN   TestTargetProviderConfig/CFG-03_defaults_OpenAI_base_URL_and_trims_optional_model_override
--- PASS: TestTargetProviderConfig (0.00s)
    --- PASS: TestTargetProviderConfig/CFG-01_defaults_target_type_to_mock_and_rejects_unknown_type (0.00s)
    --- PASS: TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets (0.00s)
        --- PASS: TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/invalid_scheme (0.00s)
        --- PASS: TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/empty_host (0.00s)
        --- PASS: TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/userinfo (0.00s)
        --- PASS: TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/query (0.00s)
        --- PASS: TestTargetProviderConfig/CFG-02_requires_API_key_and_redacts_invalid_BASE_URL_without_leaking_secrets/fragment (0.00s)
    --- PASS: TestTargetProviderConfig/CFG-03_defaults_OpenAI_base_URL_and_trims_optional_model_override (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/config	(cached)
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
ok  	github.com/CarlosAlexandredevv/TokenGate/cmd/gateway	0.151s
```

`Run fallback` - exit 0

```
=== RUN   TestFallbackGuardsAndObservability/FB-05_client_cancel_stops_immediately_without_fallback_or_recording_failure
=== RUN   TestFallbackGuardsAndObservability/OBS-01_reports_skipped_open_and_failed_counts_accurately
=== RUN   TestFallbackGuardsAndObservability/FB-06_returns_ErrAllProvidersUnavailable_when_every_target_is_OPEN
=== RUN   TestFallbackGuardsAndObservability/FB-05_post-Allow_cancel_after_prior_failure_returns_context.Canceled
=== RUN   TestFallbackGuardsAndObservability/FB-07_upstream_context.Canceled_while_parent_active_is_treated_as_retryable
--- PASS: TestFallbackGuardsAndObservability (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/FB-04_client_4xx_stops_immediately_without_fallback_or_recording_failure (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/FB-04_client_4xx_on_fallback_stops_chain_immediately (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/FB-05_client_cancel_stops_immediately_without_fallback_or_recording_failure (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/OBS-01_reports_skipped_open_and_failed_counts_accurately (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/FB-06_returns_ErrAllProvidersUnavailable_when_every_target_is_OPEN (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/FB-05_post-Allow_cancel_after_prior_failure_returns_context.Canceled (0.00s)
    --- PASS: TestFallbackGuardsAndObservability/FB-07_upstream_context.Canceled_while_parent_active_is_treated_as_retryable (0.00s)
PASS
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/fallback	0.853s
```

`Run handler` - exit 0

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
ok  	github.com/CarlosAlexandredevv/TokenGate/internal/handler	0.942s
```
