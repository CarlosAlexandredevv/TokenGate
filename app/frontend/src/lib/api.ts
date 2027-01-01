import { buildLogsQueryString } from "./format";
import { parseSSEBuffer } from "./sse";
import type {
  AdminRoutesResponse,
  APIKeyRecord,
  CreateAPIKeyPayload,
  CreateAPIKeyResponse,
  GatewayErrorEnvelope,
  ListAPIKeysResponse,
  LogsFilters,
  LogsPage,
  OverviewPreset,
  OverviewResult,
  SandboxRequestPayload,
} from "./types";

export class GatewayApiError extends Error {
  status: number;
  code?: string;
  type?: string;
  headers: Record<string, string>;

  constructor(
    message: string,
    status: number,
    opts?: { code?: string; type?: string; headers?: Record<string, string> },
  ) {
    super(message);
    this.name = "GatewayApiError";
    this.status = status;
    this.code = opts?.code;
    this.type = opts?.type;
    this.headers = opts?.headers ?? {};
  }
}

export function normalizeGatewayUrl(url: string): string {
  const trimmed = url.trim().replace(/\/+$/, "");
  return trimmed || "http://localhost:8080";
}

function collectGatewayHeaders(headers: Headers): Record<string, string> {
  const interesting = [
    "x-request-id",
    "x-gateway-mode",
    "x-gateway-provider",
    "x-gateway-model",
    "x-gateway-fallback-count",
    "x-gateway-skipped-open",
    "x-gateway-circuit-state",
    "x-gateway-pii-action",
    "x-gateway-pii-count",
    "x-ratelimit-limit",
    "x-ratelimit-remaining",
    "x-ratelimit-reset",
    "retry-after",
    "content-type",
  ];
  const out: Record<string, string> = {};
  for (const key of interesting) {
    const val = headers.get(key);
    if (val !== null) out[key] = val;
  }
  return out;
}

async function adminFetch<T>(
  gatewayUrl: string,
  adminKey: string,
  path: string,
  init?: RequestInit,
): Promise<T> {
  if (!adminKey.trim()) {
    throw new GatewayApiError(
      "ADMIN_API_KEY is required to query admin endpoints.",
      401,
      { code: "missing_admin_key", type: "authentication_error" },
    );
  }

  const base = normalizeGatewayUrl(gatewayUrl);
  let res: Response;
  try {
    res = await fetch(`${base}${path}`, {
      ...init,
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${adminKey.trim()}`,
        ...(init?.headers ?? {}),
      },
      cache: "no-store",
    });
  } catch (err) {
    throw new GatewayApiError(
      err instanceof Error
        ? `Network error contacting gateway (${err.message})`
        : "Network error contacting gateway",
      0,
      { code: "network_error", type: "network_error" },
    );
  }

  const hdrs = collectGatewayHeaders(res.headers);
  if (!res.ok) {
    let env: GatewayErrorEnvelope = {};
    try {
      env = (await res.json()) as GatewayErrorEnvelope;
    } catch {
      // Ignore non-JSON error body
    }
    throw new GatewayApiError(
      env.error?.message || `Gateway responded with HTTP ${res.status}`,
      res.status,
      { code: env.error?.code, type: env.error?.type, headers: hdrs },
    );
  }

  return (await res.json()) as T;
}

export function fetchOverview(
  gatewayUrl: string,
  adminKey: string,
  preset: OverviewPreset,
): Promise<OverviewResult> {
  return adminFetch<OverviewResult>(
    gatewayUrl,
    adminKey,
    `/admin/metrics/overview?window=${encodeURIComponent(preset)}`,
  );
}

export function fetchLogs(
  gatewayUrl: string,
  adminKey: string,
  filters: LogsFilters,
): Promise<LogsPage> {
  const qs = buildLogsQueryString(filters);
  const path = qs ? `/admin/logs?${qs}` : "/admin/logs";
  return adminFetch<LogsPage>(gatewayUrl, adminKey, path);
}

export function fetchRoutes(
  gatewayUrl: string,
  adminKey: string,
): Promise<AdminRoutesResponse> {
  return adminFetch<AdminRoutesResponse>(gatewayUrl, adminKey, "/admin/routes");
}

export function fetchAPIKeys(
  gatewayUrl: string,
  adminKey: string,
  tenantId?: string,
): Promise<ListAPIKeysResponse> {
  const qs = tenantId?.trim()
    ? `?tenant_id=${encodeURIComponent(tenantId.trim())}`
    : "";
  return adminFetch<ListAPIKeysResponse>(
    gatewayUrl,
    adminKey,
    `/admin/keys${qs}`,
  );
}

export function createAPIKey(
  gatewayUrl: string,
  adminKey: string,
  payload: CreateAPIKeyPayload,
): Promise<CreateAPIKeyResponse> {
  return adminFetch<CreateAPIKeyResponse>(gatewayUrl, adminKey, "/admin/keys", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export function revokeAPIKey(
  gatewayUrl: string,
  adminKey: string,
  id: string,
): Promise<APIKeyRecord> {
  return adminFetch<APIKeyRecord>(
    gatewayUrl,
    adminKey,
    `/admin/keys/${encodeURIComponent(id)}/revoke`,
    { method: "POST" },
  );
}

export interface SandboxExecutionResult {
  ok: boolean;
  status: number;
  content: string;
  rawBody: string;
  headers: Record<string, string>;
  totalLatencyMs: number;
  ttftMs: number | null;
  errorCode?: string;
  errorMessage?: string;
}

/**
 * Calls POST /sandbox/chat/completions strictly WITHOUT Authorization headers.
 */
export async function sendSandboxRequest(
  gatewayUrl: string,
  payload: SandboxRequestPayload,
  onDelta?: (textSoFar: string, ttftMs: number | null) => void,
): Promise<SandboxExecutionResult> {
  const base = normalizeGatewayUrl(gatewayUrl);
  const start = performance.now();

  let res: Response;
  try {
    res = await fetch(`${base}/sandbox/chat/completions`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
      cache: "no-store",
    });
  } catch (err) {
    return {
      ok: false,
      status: 0,
      content: "",
      rawBody: "",
      headers: {},
      totalLatencyMs: Math.round(performance.now() - start),
      ttftMs: null,
      errorCode: "network_error",
      errorMessage:
        err instanceof Error
          ? `Could not reach gateway at ${base}: ${err.message}`
          : "Network error contacting sandbox endpoint",
    };
  }

  const headers = collectGatewayHeaders(res.headers);
  const contentType = res.headers.get("content-type") ?? "";

  if (!res.ok) {
    const rawBody = await res.text();
    let env: GatewayErrorEnvelope = {};
    try {
      env = JSON.parse(rawBody) as GatewayErrorEnvelope;
    } catch {
      // Non-JSON error response
    }
    return {
      ok: false,
      status: res.status,
      content: "",
      rawBody,
      headers,
      totalLatencyMs: Math.round(performance.now() - start),
      ttftMs: null,
      errorCode: env.error?.code,
      errorMessage:
        env.error?.message || `Sandbox responded with HTTP ${res.status}`,
    };
  }

  if (payload.stream && contentType.includes("text/event-stream") && res.body) {
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let fullText = "";
    let ttftMs: number | null = null;
    const rawEvents: string[] = [];
    let streamError: string | undefined;

    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const parsed = parseSSEBuffer(buffer);
      buffer = parsed.remaining;
      if (parsed.frame.rawEvents.length > 0) {
        rawEvents.push(...parsed.frame.rawEvents);
      }
      if (parsed.frame.errorMessage) {
        streamError = parsed.frame.errorMessage;
      }
      if (parsed.frame.textDelta) {
        if (ttftMs === null) {
          ttftMs = Math.round(performance.now() - start);
        }
        fullText += parsed.frame.textDelta;
        onDelta?.(fullText, ttftMs);
      }
      if (parsed.frame.done) break;
    }

    return {
      ok: !streamError,
      status: res.status,
      content: fullText,
      rawBody: rawEvents.join("\n\n"),
      headers,
      totalLatencyMs: Math.round(performance.now() - start),
      ttftMs,
      errorMessage: streamError,
    };
  }

  const rawBody = await res.text();
  let content = "";
  try {
    const parsed = JSON.parse(rawBody) as {
      choices?: Array<{ message?: { content?: string } }>;
    };
    content = parsed.choices?.[0]?.message?.content ?? "";
  } catch {
    content = rawBody;
  }

  return {
    ok: true,
    status: res.status,
    content,
    rawBody,
    headers,
    totalLatencyMs: Math.round(performance.now() - start),
    ttftMs: null,
  };
}
