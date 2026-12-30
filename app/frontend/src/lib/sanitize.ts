import type {
  APIKeyListResponse,
  APIKeyRecord,
  APIKeyStatus,
  AdminRoutesResponse,
  BudgetSummary,
  CircuitBreakerSnapshot,
  CircuitBreakerState,
  CircuitBreakerSummary,
  CreateAPIKeyResponse,
  LogEntry,
  LogsPage,
  LogsPagination,
  ModelBreakdown,
  OverviewBreakdowns,
  OverviewResult,
  OverviewSummary,
  OverviewWindow,
  PIIPolicy,
  ProviderBreakdown,
  RouteTargetWithBreaker,
  RouteView,
  StatusBreakdown,
  TimeseriesBucket,
} from "./types";

function asRecord(raw: unknown): Record<string, unknown> {
  return raw !== null && typeof raw === "object" && !Array.isArray(raw)
    ? (raw as Record<string, unknown>)
    : {};
}

function asString(v: unknown, fallback = ""): string {
  return typeof v === "string" ? v : fallback;
}

function asOptionalString(v: unknown): string | undefined {
  return typeof v === "string" && v.length > 0 ? v : undefined;
}

function asNullableString(v: unknown): string | null {
  return typeof v === "string" && v.length > 0 ? v : null;
}

function asNumber(v: unknown, fallback = 0): number {
  return typeof v === "number" && Number.isFinite(v) ? v : fallback;
}

function asOptionalNumber(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

function asNullableNumber(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}

function asBoolean(v: unknown, fallback = false): boolean {
  return typeof v === "boolean" ? v : fallback;
}

function asStringArray(v: unknown): string[] {
  if (!Array.isArray(v)) return [];
  return v.filter((item): item is string => typeof item === "string");
}

function asBreakerState(v: unknown): CircuitBreakerState {
  if (v === "open" || v === "half-open" || v === "closed") {
    return v;
  }
  return "closed";
}

function asKeyStatus(v: unknown): APIKeyStatus {
  return v === "revoked" ? "revoked" : "active";
}

function asNullablePIIPolicy(v: unknown): PIIPolicy | null {
  if (v === "off" || v === "block" || v === "redact") {
    return v;
  }
  return null;
}

export function sanitizeOverviewResult(raw: unknown): OverviewResult {
  const obj = asRecord(raw);
  const w = asRecord(obj.window);
  const s = asRecord(obj.summary);
  const b = asRecord(s.budget_summary);
  const br = asRecord(obj.breakdowns);

  const windowOut: OverviewWindow = {
    from: asString(w.from),
    to: asString(w.to),
    bucket_interval: asString(w.bucket_interval),
  };
  const preset = asOptionalString(w.preset);
  if (preset) windowOut.preset = preset;

  const budgetSummary: BudgetSummary = {
    billing_month: asString(b.billing_month),
    active_keys_with_budget: asNumber(b.active_keys_with_budget),
    total_budget_micro_usd: asNumber(b.total_budget_micro_usd),
    total_budget_usd: asNumber(b.total_budget_usd),
    total_spent_micro_usd: asNumber(b.total_spent_micro_usd),
    total_spent_usd: asNumber(b.total_spent_usd),
    utilization_pct: asNumber(b.utilization_pct),
  };

  const summary: OverviewSummary = {
    total_requests: asNumber(s.total_requests),
    error_count: asNumber(s.error_count),
    fallback_count: asNumber(s.fallback_count),
    error_rate: asNumber(s.error_rate),
    fallback_rate: asNumber(s.fallback_rate),
    total_cost_micro_usd: asNumber(s.total_cost_micro_usd),
    total_cost_usd: asNumber(s.total_cost_usd),
    latency_p50_ms: asNumber(s.latency_p50_ms),
    latency_p95_ms: asNumber(s.latency_p95_ms),
    prompt_tokens: asNumber(s.prompt_tokens),
    completion_tokens: asNumber(s.completion_tokens),
    total_tokens: asNumber(s.total_tokens),
    budget_summary: budgetSummary,
  };

  const byProvider: ProviderBreakdown[] = Array.isArray(br.by_provider)
    ? br.by_provider.map((item) => {
        const p = asRecord(item);
        return {
          provider: asString(p.provider),
          requests: asNumber(p.requests),
          errors: asNumber(p.errors),
          cost_micro_usd: asNumber(p.cost_micro_usd),
          cost_usd: asNumber(p.cost_usd),
          latency_p95_ms: asNumber(p.latency_p95_ms),
        };
      })
    : [];

  const byModel: ModelBreakdown[] = Array.isArray(br.by_model)
    ? br.by_model.map((item) => {
        const m = asRecord(item);
        return {
          model: asString(m.model),
          requests: asNumber(m.requests),
          errors: asNumber(m.errors),
          cost_micro_usd: asNumber(m.cost_micro_usd),
          cost_usd: asNumber(m.cost_usd),
          total_tokens: asNumber(m.total_tokens),
        };
      })
    : [];

  const byStatus: StatusBreakdown[] = Array.isArray(br.by_status)
    ? br.by_status.map((item) => {
        const st = asRecord(item);
        return {
          status_code: asNumber(st.status_code),
          status_class: asString(st.status_class),
          requests: asNumber(st.requests),
        };
      })
    : [];

  const breakdowns: OverviewBreakdowns = {
    by_provider: byProvider,
    by_model: byModel,
    by_status: byStatus,
  };

  const timeseries: TimeseriesBucket[] = Array.isArray(obj.timeseries)
    ? obj.timeseries.map((item) => {
        const t = asRecord(item);
        return {
          timestamp: asString(t.timestamp),
          requests: asNumber(t.requests),
          errors: asNumber(t.errors),
          fallbacks: asNumber(t.fallbacks),
          cost_micro_usd: asNumber(t.cost_micro_usd),
          cost_usd: asNumber(t.cost_usd),
          latency_p95_ms: asNumber(t.latency_p95_ms),
          total_tokens: asNumber(t.total_tokens),
        };
      })
    : [];

  return {
    window: windowOut,
    summary,
    breakdowns,
    timeseries,
  };
}

export function sanitizeLogEntry(raw: unknown): LogEntry {
  const obj = asRecord(raw);
  const entry: LogEntry = {
    event_id: asString(obj.event_id),
    request_id: asString(obj.request_id),
    timestamp: asString(obj.timestamp),
    tenant_id: asString(obj.tenant_id),
    api_key_id: asString(obj.api_key_id),
    provider: asString(obj.provider),
    model: asString(obj.model),
    stream: asBoolean(obj.stream),
    status_code: asNumber(obj.status_code),
    outcome: asString(obj.outcome),
    prompt_tokens: asNumber(obj.prompt_tokens),
    completion_tokens: asNumber(obj.completion_tokens),
    total_tokens: asNumber(obj.total_tokens),
    cost_micro_usd: asNumber(obj.cost_micro_usd),
    cost_usd: asNumber(obj.cost_usd),
    latency_ms: asNumber(obj.latency_ms),
    fallback_used: asBoolean(obj.fallback_used),
    fallback_count: asNumber(obj.fallback_count),
    skipped_open_count: asNumber(obj.skipped_open_count),
    pii_entities_count: asNumber(obj.pii_entities_count),
  };

  const apiKeyPrefix = asOptionalString(obj.api_key_prefix);
  if (apiKeyPrefix) entry.api_key_prefix = apiKeyPrefix;

  const errorType = asOptionalString(obj.error_type);
  if (errorType) entry.error_type = errorType;

  const errorCode = asOptionalString(obj.error_code);
  if (errorCode) entry.error_code = errorCode;

  const usageSource = asOptionalString(obj.usage_source);
  if (usageSource) entry.usage_source = usageSource;

  const ttft = asOptionalNumber(obj.ttft_ms);
  if (ttft !== undefined) entry.ttft_ms = ttft;

  const piiAction = asOptionalString(obj.pii_action);
  if (piiAction) entry.pii_action = piiAction;

  if (Array.isArray(obj.pii_types)) {
    const types = asStringArray(obj.pii_types);
    if (types.length > 0) entry.pii_types = types;
  }

  return entry;
}

export function sanitizeLogsPage(raw: unknown): LogsPage {
  const obj = asRecord(raw);
  const pag = asRecord(obj.pagination);

  const data: LogEntry[] = Array.isArray(obj.data)
    ? obj.data.map(sanitizeLogEntry)
    : [];

  const pagination: LogsPagination = {
    limit: asNumber(pag.limit, 50),
    offset: asNumber(pag.offset, 0),
    total: asNumber(pag.total, 0),
    has_more: asBoolean(pag.has_more, false),
  };

  return { data, pagination };
}

function sanitizeBreakerSnapshot(raw: unknown): CircuitBreakerSnapshot {
  const obj = asRecord(raw);
  const snap: CircuitBreakerSnapshot = {
    provider: asString(obj.provider),
    state: asBreakerState(obj.state),
    failures: asNumber(obj.failures),
    failure_threshold: asNumber(obj.failure_threshold),
    cooldown_ms: asNumber(obj.cooldown_ms),
  };
  const openUntil = asOptionalString(obj.open_until);
  if (openUntil) snap.open_until = openUntil;
  const probeUntil = asOptionalString(obj.probe_until);
  if (probeUntil) snap.probe_until = probeUntil;
  if (obj.unavailable === true) snap.unavailable = true;
  return snap;
}

export function sanitizeRoutesResponse(raw: unknown): AdminRoutesResponse {
  const obj = asRecord(raw);
  const cfg = asRecord(obj.circuit_breaker_config);

  const circuitBreakerConfig: CircuitBreakerSummary = {
    failure_threshold: asNumber(cfg.failure_threshold),
    cooldown_ms: asNumber(cfg.cooldown_ms),
    half_open_max_probes: asNumber(cfg.half_open_max_probes),
    probe_lease_ms: asNumber(cfg.probe_lease_ms),
  };

  const routes: RouteView[] = Array.isArray(obj.routes)
    ? obj.routes.map((rRaw) => {
        const r = asRecord(rRaw);
        const targets: RouteTargetWithBreaker[] = Array.isArray(r.targets)
          ? r.targets.map((tRaw) => {
              const t = asRecord(tRaw);
              const target: RouteTargetWithBreaker = {
                name: asString(t.name),
                type: asString(t.type),
                priority: asNumber(t.priority),
                has_api_key: asBoolean(t.has_api_key),
                circuit_breaker: sanitizeBreakerSnapshot(t.circuit_breaker),
              };
              const model = asOptionalString(t.model);
              if (model) target.model = model;
              const baseUrl = asOptionalString(t.base_url);
              if (baseUrl) target.base_url = baseUrl;
              return target;
            })
          : [];
        return {
          id: asString(r.id),
          pattern: asString(r.pattern),
          fallback_chain: asStringArray(r.fallback_chain),
          targets,
        };
      })
    : [];

  return {
    attempt_timeout_ms: asNumber(obj.attempt_timeout_ms),
    circuit_breaker_config: circuitBreakerConfig,
    routes,
  };
}

export function sanitizeKeyRecord(raw: unknown): APIKeyRecord {
  const obj = asRecord(raw);
  return {
    id: asString(obj.id),
    tenant_id: asString(obj.tenant_id),
    name: asString(obj.name),
    key_prefix: asString(obj.key_prefix),
    allowed_models: asStringArray(obj.allowed_models),
    rpm_limit: asNullableNumber(obj.rpm_limit),
    tpm_limit: asNullableNumber(obj.tpm_limit),
    monthly_budget_micro_usd: asNullableNumber(obj.monthly_budget_micro_usd),
    pii_policy: asNullablePIIPolicy(obj.pii_policy),
    status: asKeyStatus(obj.status),
    created_at: asString(obj.created_at),
    revoked_at: asNullableString(obj.revoked_at),
    expires_at: asNullableString(obj.expires_at),
  };
}

export function sanitizeKeysListResponse(raw: unknown): APIKeyListResponse {
  const obj = asRecord(raw);
  return {
    data: Array.isArray(obj.data) ? obj.data.map(sanitizeKeyRecord) : [],
  };
}

export function sanitizeCreateKeyResponse(raw: unknown): CreateAPIKeyResponse {
  const obj = asRecord(raw);
  return {
    ...sanitizeKeyRecord(obj),
    api_key: asString(obj.api_key),
  };
}
