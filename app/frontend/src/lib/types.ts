export type OverviewPreset = "24h" | "7d" | "30d";
export type PIIPolicy = "off" | "block" | "redact";
export type CircuitState = "closed" | "open" | "half-open";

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
  breakdowns: {
    by_provider: ProviderBreakdown[];
    by_model: ModelBreakdown[];
    by_status: StatusBreakdown[];
  };
  timeseries: TimeseriesBucket[];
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

export interface LogsPagination {
  limit: number;
  offset: number;
  total: number;
  has_more: boolean;
}

export interface LogsPage {
  data: LogEntry[];
  pagination: LogsPagination;
}

export interface LogsFilters {
  limit?: number;
  offset?: number;
  api_key_id?: string;
  provider?: string;
  model?: string;
  status?: string;
  pii_action?: string;
  request_id?: string;
}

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
  status: "active" | "revoked";
  created_at: string;
  revoked_at: string | null;
  expires_at: string | null;
}

export interface CreateAPIKeyPayload {
  tenant_id: string;
  name: string;
  allowed_models?: string[];
  rpm_limit?: number | null;
  tpm_limit?: number | null;
  monthly_budget_micro_usd?: number | null;
  pii_policy?: PIIPolicy | null;
  expires_at?: string | null;
}

export interface CreateAPIKeyResponse extends APIKeyRecord {
  api_key: string;
}

export interface ListAPIKeysResponse {
  data: APIKeyRecord[];
}

export interface CircuitBreakerSnapshot {
  provider: string;
  state: CircuitState;
  failure_count?: number;
  failure_threshold?: number;
  cooldown_ms?: number;
  open_until?: string;
  unavailable?: boolean;
}

export interface CircuitBreakerSummary {
  failure_threshold: number;
  cooldown_ms: number;
  half_open_max_probes: number;
  probe_lease_ms: number;
}

export interface RouteTarget {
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
  targets: RouteTarget[];
}

export interface AdminRoutesResponse {
  attempt_timeout_ms: number;
  circuit_breaker_config: CircuitBreakerSummary;
  routes: RouteView[];
}

export interface SandboxControls {
  latency_ms?: number;
  inject_error?: 0 | 429 | 500;
  enable_fallback?: boolean;
  pii_policy?: PIIPolicy;
  reset_breaker?: boolean;
}

export interface SandboxRequestPayload {
  model: string;
  messages: Array<{ role: "system" | "user" | "assistant"; content: string }>;
  stream: boolean;
  sandbox: SandboxControls;
}

export interface GatewayErrorEnvelope {
  error?: {
    type?: string;
    code?: string;
    message?: string;
  };
}
