import type {
  AdminRoutesResponse,
  APIKeyRecord,
  LogEntry,
  LogsPage,
  OverviewPreset,
  OverviewResult,
} from "./types";

const HOUR = 3600_000;

export function getDemoOverview(preset: OverviewPreset): OverviewResult {
  const now = new Date();
  const points = preset === "24h" ? 24 : preset === "7d" ? 28 : 30;
  const stepMs =
    preset === "24h" ? HOUR : preset === "7d" ? 6 * HOUR : 24 * HOUR;
  const interval = preset === "24h" ? "1h" : preset === "7d" ? "6h" : "1d";

  const timeseries = Array.from({ length: points }, (_, idx) => {
    const ts = new Date(now.getTime() - (points - 1 - idx) * stepMs);
    const wave = Math.sin(idx * 0.6) * 0.25 + 1;
    const baseReq = Math.round(
      (preset === "24h" ? 420 : preset === "7d" ? 1850 : 6200) * wave,
    );
    const errors = Math.max(0, Math.round(baseReq * (idx === points - 6 ? 0.048 : 0.011)));
    const fallbacks = Math.max(0, Math.round(baseReq * (idx === points - 6 ? 0.09 : 0.024)));
    const costMicro = baseReq * 1120;
    return {
      timestamp: ts.toISOString(),
      requests: baseReq,
      errors,
      fallbacks,
      cost_micro_usd: costMicro,
      cost_usd: Number((costMicro / 1_000_000).toFixed(4)),
      latency_p95_ms: Math.round(18 + (idx === points - 6 ? 19 : (idx % 5) * 2.1)),
      total_tokens: baseReq * 465,
    };
  });

  const totalRequests = timeseries.reduce((s, b) => s + b.requests, 0);
  const errorCount = timeseries.reduce((s, b) => s + b.errors, 0);
  const fallbackCount = timeseries.reduce((s, b) => s + b.fallbacks, 0);
  const totalCostMicro = timeseries.reduce((s, b) => s + b.cost_micro_usd, 0);
  const totalTokens = timeseries.reduce((s, b) => s + b.total_tokens, 0);

  return {
    window: {
      from: timeseries[0].timestamp,
      to: timeseries[timeseries.length - 1].timestamp,
      preset,
      bucket_interval: interval,
    },
    summary: {
      total_requests: totalRequests,
      error_count: errorCount,
      fallback_count: fallbackCount,
      error_rate: Number((errorCount / totalRequests).toFixed(4)),
      fallback_rate: Number((fallbackCount / totalRequests).toFixed(4)),
      total_cost_micro_usd: totalCostMicro,
      total_cost_usd: Number((totalCostMicro / 1_000_000).toFixed(4)),
      latency_p50_ms: 10,
      latency_p95_ms: 20,
      prompt_tokens: Math.round(totalTokens * 0.62),
      completion_tokens: Math.round(totalTokens * 0.38),
      total_tokens: totalTokens,
      budget_summary: {
        billing_month: now.toISOString().slice(0, 7),
        active_keys_with_budget: 4,
        total_budget_micro_usd: 250_000_000,
        total_budget_usd: 250,
        total_spent_micro_usd: 142_380_000,
        total_spent_usd: 142.38,
        utilization_pct: 56.95,
      },
    },
    breakdowns: {
      by_provider: [
        { provider: "openai", requests: Math.round(totalRequests * 0.68), errors: Math.round(errorCount * 0.5), cost_micro_usd: Math.round(totalCostMicro * 0.72), cost_usd: Number(((totalCostMicro * 0.72) / 1e6).toFixed(2)), latency_p95_ms: 21 },
        { provider: "anthropic", requests: Math.round(totalRequests * 0.21), errors: Math.round(errorCount * 0.3), cost_micro_usd: Math.round(totalCostMicro * 0.22), cost_usd: Number(((totalCostMicro * 0.22) / 1e6).toFixed(2)), latency_p95_ms: 24 },
        { provider: "gemini", requests: Math.round(totalRequests * 0.08), errors: Math.round(errorCount * 0.15), cost_micro_usd: Math.round(totalCostMicro * 0.06), cost_usd: Number(((totalCostMicro * 0.06) / 1e6).toFixed(2)), latency_p95_ms: 16 },
        { provider: "mock", requests: Math.round(totalRequests * 0.03), errors: 0, cost_micro_usd: 0, cost_usd: 0, latency_p95_ms: 9 },
      ],
      by_model: [
        { model: "gpt-4o-mini", requests: Math.round(totalRequests * 0.51), errors: Math.round(errorCount * 0.35), cost_micro_usd: Math.round(totalCostMicro * 0.31), cost_usd: Number(((totalCostMicro * 0.31) / 1e6).toFixed(2)), total_tokens: Math.round(totalTokens * 0.52) },
        { model: "gpt-4o", requests: Math.round(totalRequests * 0.17), errors: Math.round(errorCount * 0.25), cost_micro_usd: Math.round(totalCostMicro * 0.41), cost_usd: Number(((totalCostMicro * 0.41) / 1e6).toFixed(2)), total_tokens: Math.round(totalTokens * 0.19) },
        { model: "claude-3-5-sonnet", requests: Math.round(totalRequests * 0.21), errors: Math.round(errorCount * 0.3), cost_micro_usd: Math.round(totalCostMicro * 0.22), cost_usd: Number(((totalCostMicro * 0.22) / 1e6).toFixed(2)), total_tokens: Math.round(totalTokens * 0.21) },
        { model: "gemini-2.0-flash", requests: Math.round(totalRequests * 0.11), errors: Math.round(errorCount * 0.1), cost_micro_usd: Math.round(totalCostMicro * 0.06), cost_usd: Number(((totalCostMicro * 0.06) / 1e6).toFixed(2)), total_tokens: Math.round(totalTokens * 0.08) },
      ],
      by_status: [
        { status_code: 200, status_class: "2xx", requests: Math.round(totalRequests * 0.968) },
        { status_code: 422, status_class: "4xx", requests: Math.round(totalRequests * 0.014) },
        { status_code: 429, status_class: "4xx", requests: Math.round(totalRequests * 0.009) },
        { status_code: 402, status_class: "4xx", requests: Math.round(totalRequests * 0.003) },
        { status_code: 502, status_class: "5xx", requests: Math.round(totalRequests * 0.006) },
      ],
    },
    timeseries,
  };
}

export const DEMO_LOGS: LogEntry[] = [
  {
    event_id: "evt_01j8a91",
    request_id: "req_9f4b2a10c8e1",
    timestamp: new Date(Date.now() - 45_000).toISOString(),
    tenant_id: "acme-prod",
    api_key_id: "k_prod_01",
    api_key_prefix: "sk-gw-a8f31c",
    provider: "openai",
    model: "gpt-4o-mini",
    stream: true,
    status_code: 200,
    outcome: "success",
    prompt_tokens: 184,
    completion_tokens: 312,
    total_tokens: 496,
    usage_source: "provider",
    cost_micro_usd: 215,
    cost_usd: 0.000215,
    latency_ms: 14,
    ttft_ms: 9,
    fallback_used: false,
    fallback_count: 0,
    skipped_open_count: 0,
    pii_action: "redacted",
    pii_entities_count: 2,
    pii_types: ["CPF", "EMAIL"],
  },
  {
    event_id: "evt_01j8a88",
    request_id: "req_7c1d8802b510",
    timestamp: new Date(Date.now() - 180_000).toISOString(),
    tenant_id: "fintech-br",
    api_key_id: "k_fin_02",
    api_key_prefix: "sk-gw-f29d0e",
    provider: "anthropic",
    model: "claude-3-5-sonnet",
    stream: false,
    status_code: 200,
    outcome: "success",
    prompt_tokens: 612,
    completion_tokens: 410,
    total_tokens: 1022,
    usage_source: "provider",
    cost_micro_usd: 7986,
    cost_usd: 0.007986,
    latency_ms: 21,
    fallback_used: true,
    fallback_count: 1,
    skipped_open_count: 0,
    pii_action: "none",
    pii_entities_count: 0,
  },
  {
    event_id: "evt_01j8a72",
    request_id: "req_4e0a319f88d2",
    timestamp: new Date(Date.now() - 420_000).toISOString(),
    tenant_id: "fintech-br",
    api_key_id: "k_fin_02",
    api_key_prefix: "sk-gw-f29d0e",
    provider: "gateway",
    model: "gpt-4o",
    stream: false,
    status_code: 422,
    outcome: "blocked",
    error_type: "invalid_request_error",
    error_code: "pii_detected",
    prompt_tokens: 0,
    completion_tokens: 0,
    total_tokens: 0,
    cost_micro_usd: 0,
    cost_usd: 0,
    latency_ms: 3,
    fallback_used: false,
    fallback_count: 0,
    skipped_open_count: 0,
    pii_action: "blocked",
    pii_entities_count: 1,
    pii_types: ["CREDIT_CARD"],
  },
  {
    event_id: "evt_01j8a60",
    request_id: "req_2b77f901c3a9",
    timestamp: new Date(Date.now() - 900_000).toISOString(),
    tenant_id: "acme-prod",
    api_key_id: "k_prod_03",
    api_key_prefix: "sk-gw-77c4aa",
    provider: "gemini",
    model: "gemini-2.0-flash",
    stream: true,
    status_code: 429,
    outcome: "rate_limited",
    error_type: "rate_limit_error",
    error_code: "rpm_exceeded",
    prompt_tokens: 0,
    completion_tokens: 0,
    total_tokens: 0,
    cost_micro_usd: 0,
    cost_usd: 0,
    latency_ms: 2,
    fallback_used: false,
    fallback_count: 0,
    skipped_open_count: 0,
    pii_action: "none",
    pii_entities_count: 0,
  },
  {
    event_id: "evt_01j8a44",
    request_id: "req_11c2d3e4f5a6",
    timestamp: new Date(Date.now() - 1_500_000).toISOString(),
    tenant_id: "analytics-lab",
    api_key_id: "k_lab_04",
    api_key_prefix: "sk-gw-19b0ff",
    provider: "openai",
    model: "gpt-4o",
    stream: false,
    status_code: 502,
    outcome: "error",
    error_type: "upstream_error",
    error_code: "upstream_5xx",
    prompt_tokens: 240,
    completion_tokens: 0,
    total_tokens: 240,
    cost_micro_usd: 0,
    cost_usd: 0,
    latency_ms: 29,
    fallback_used: true,
    fallback_count: 1,
    skipped_open_count: 1,
    pii_action: "none",
    pii_entities_count: 0,
  },
];

export function getDemoLogs(): LogsPage {
  return {
    data: DEMO_LOGS,
    pagination: {
      limit: 50,
      offset: 0,
      total: DEMO_LOGS.length,
      has_more: false,
    },
  };
}

export const DEMO_KEYS: APIKeyRecord[] = [
  {
    id: "k_prod_01",
    tenant_id: "acme-prod",
    name: "Checkout Assistant",
    key_prefix: "sk-gw-a8f31c",
    allowed_models: ["gpt-4o-mini", "gpt-4o"],
    rpm_limit: 120,
    tpm_limit: 200000,
    monthly_budget_micro_usd: 100_000_000,
    pii_policy: "redact",
    status: "active",
    created_at: "2026-12-01T10:15:00Z",
    revoked_at: null,
    expires_at: null,
  },
  {
    id: "k_fin_02",
    tenant_id: "fintech-br",
    name: "Risk Triage Agent",
    key_prefix: "sk-gw-f29d0e",
    allowed_models: ["claude-3-5-sonnet", "gpt-4o"],
    rpm_limit: 60,
    tpm_limit: 120000,
    monthly_budget_micro_usd: 80_000_000,
    pii_policy: "block",
    status: "active",
    created_at: "2026-12-08T14:30:00Z",
    revoked_at: null,
    expires_at: "2027-06-01T00:00:00Z",
  },
  {
    id: "k_lab_04",
    tenant_id: "analytics-lab",
    name: "Staging Eval Key",
    key_prefix: "sk-gw-19b0ff",
    allowed_models: [],
    rpm_limit: 30,
    tpm_limit: 50000,
    monthly_budget_micro_usd: 20_000_000,
    pii_policy: "off",
    status: "revoked",
    created_at: "2026-11-12T08:00:00Z",
    revoked_at: "2026-12-20T18:22:00Z",
    expires_at: null,
  },
];

export const DEMO_ROUTES: AdminRoutesResponse = {
  attempt_timeout_ms: 15000,
  circuit_breaker_config: {
    failure_threshold: 5,
    cooldown_ms: 30000,
    half_open_max_probes: 1,
    probe_lease_ms: 10000,
  },
  routes: [
    {
      id: "default",
      pattern: "*",
      fallback_chain: ["openai", "anthropic", "gemini"],
      targets: [
        {
          name: "openai",
          type: "openai_compatible",
          model: "gpt-4o-mini",
          base_url: "https://api.openai.com/v1",
          priority: 1,
          has_api_key: true,
          circuit_breaker: {
            provider: "openai",
            state: "closed",
            failure_count: 0,
            failure_threshold: 5,
            cooldown_ms: 30000,
          },
        },
        {
          name: "anthropic",
          type: "openai_compatible",
          model: "claude-3-5-sonnet",
          base_url: "https://api.anthropic.com/v1",
          priority: 2,
          has_api_key: true,
          circuit_breaker: {
            provider: "anthropic",
            state: "half-open",
            failure_count: 5,
            failure_threshold: 5,
            cooldown_ms: 30000,
          },
        },
        {
          name: "gemini",
          type: "mock",
          model: "gemini-2.0-flash",
          base_url: "",
          priority: 3,
          has_api_key: false,
          circuit_breaker: {
            provider: "gemini",
            state: "closed",
            failure_count: 0,
            failure_threshold: 5,
            cooldown_ms: 30000,
          },
        },
      ],
    },
  ],
};
