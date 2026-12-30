export interface ApiErrorEnvelope {
  error?: {
    type?: string;
    code?: string;
    message?: string;
  };
}

export interface OverviewWindow {
  from: string;
  to: string;
  preset?: string;
  bucket_interval: string;
}

export interface BudgetSummary {
  billing_month: string;
  active_keys_with_budget: number;
  total_budget_micro_usd: number;
  total_budget_usd: number;
  total_spent_micro_usd: number;
  total_spent_usd: number;
  utilization_pct: number;
}

export interface OverviewSummary {
  total_requests: number;
  error_count: number;
  fallback_count: number;
  error_rate: number;
  fallback_rate: number;
  total_cost_micro_usd: number;
  total_cost_usd: number;
  latency_p50_ms: number;
  latency_p95_ms: number;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  budget_summary: BudgetSummary;
}

export interface ProviderBreakdown {
  provider: string;
  requests: number;
  errors: number;
  cost_micro_usd: number;
  cost_usd: number;
  latency_p95_ms: number;
}

export interface ModelBreakdown {
  model: string;
  requests: number;
  errors: number;
  cost_micro_usd: number;
  cost_usd: number;
  total_tokens: number;
}

export interface StatusBreakdown {
  status_code: number;
  status_class: string;
  requests: number;
}

export interface OverviewBreakdowns {
  by_provider: ProviderBreakdown[];
  by_model: ModelBreakdown[];
  by_status: StatusBreakdown[];
}

export interface TimeseriesBucket {
  timestamp: string;
  requests: number;
  errors: number;
  fallbacks: number;
  cost_micro_usd: number;
  cost_usd: number;
  latency_p95_ms: number;
  total_tokens: number;
}

export interface OverviewResult {
  window: OverviewWindow;
  summary: OverviewSummary;
  breakdowns: OverviewBreakdowns;
  timeseries: TimeseriesBucket[];
}

export interface LogsPagination {
  limit: number;
  offset: number;
  total: number;
  has_more: boolean;
}

export interface LogEntry {
  event_id: string;
  request_id: string;
  timestamp: string;
  tenant_id: string;
  api_key_id: string;
  api_key_prefix?: string;
  provider: string;
  model: string;
  stream: boolean;
  status_code: number;
  outcome: string;
  error_type?: string;
  error_code?: string;
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens: number;
  usage_source?: string;
  cost_micro_usd: number;
  cost_usd: number;
  latency_ms: number;
  ttft_ms?: number;
  fallback_used: boolean;
  fallback_count: number;
  skipped_open_count: number;
  pii_action?: string;
  pii_entities_count: number;
  pii_types?: string[];
}

export interface LogsPage {
  data: LogEntry[];
  pagination: LogsPagination;
}

export interface CircuitBreakerSummary {
  failure_threshold: number;
  cooldown_ms: number;
  half_open_max_probes: number;
  probe_lease_ms: number;
}

export type CircuitBreakerState = "closed" | "open" | "half-open";

export interface CircuitBreakerSnapshot {
  provider: string;
  state: CircuitBreakerState;
  failures: number;
  failure_threshold: number;
  cooldown_ms: number;
  open_until?: string;
  probe_until?: string;
  unavailable?: boolean;
}

export interface RouteTargetWithBreaker {
  name: string;
  type: string;
  model?: string;
  base_url?: string;
  priority: number;
  has_api_key: boolean;
  circuit_breaker: CircuitBreakerSnapshot;
}

export interface RouteView {
  id: string;
  pattern: string;
  fallback_chain: string[];
  targets: RouteTargetWithBreaker[];
}

export interface AdminRoutesResponse {
  attempt_timeout_ms: number;
  circuit_breaker_config: CircuitBreakerSummary;
  routes: RouteView[];
}

export type APIKeyStatus = "active" | "revoked";
export type PIIPolicy = "off" | "block" | "redact";

export interface APIKeyRecord {
  id: string;
  tenant_id: string;
  name: string;
  key_prefix: string;
  allowed_models: string[];
  rpm_limit: number | null;
  tpm_limit: number | null;
  monthly_budget_micro_usd: number | null;
  pii_policy: PIIPolicy | null;
  status: APIKeyStatus;
  created_at: string;
  revoked_at: string | null;
  expires_at: string | null;
}

export interface APIKeyListResponse {
  data: APIKeyRecord[];
}

export interface CreateAPIKeyResponse extends APIKeyRecord {
  api_key: string;
}

export interface CreateKeyPayload {
  tenant_id: string;
  name: string;
  allowed_models: string[];
  rpm_limit?: number | null;
  tpm_limit?: number | null;
  monthly_budget_micro_usd?: number | null;
  pii_policy?: PIIPolicy | null;
  expires_at?: string | null;
}

export const ANALYTICS_CONSTANTS = {
  DEFAULT_WINDOW: "24h" as const,
  DEFAULT_LOGS_LIMIT: 50,
  MAX_LOGS_LIMIT: 200,
  MAX_LOGS_OFFSET: 100000,
  MAX_FILTER_FIELD_BYTES: 128,
};

export const API_KEY_CONSTANTS = {
  MAX_FIELD_BYTES: 128,
  MAX_ALLOWED_MODELS: 100,
  MAX_RATE_LIMIT: 2_147_483_647,
  MAX_BUDGET_MICRO_USD: 9_000_000_000_000,
};
