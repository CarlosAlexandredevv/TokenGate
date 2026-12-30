import { getGatewayBaseUrl } from "./env";
import {
  sanitizeCreateKeyResponse,
  sanitizeKeyRecord,
  sanitizeKeysListResponse,
  sanitizeLogsPage,
  sanitizeOverviewResult,
  sanitizeRoutesResponse,
} from "./sanitize";
import {
  buildClearSessionCookieHeader,
  buildSessionCookieHeader,
  extractCookieValue,
  sealSession,
  shouldUseSecureCookie,
  unsealSession,
} from "./session";

export type UpstreamKind =
  | "overview"
  | "logs"
  | "routes"
  | "keys_list"
  | "keys_create"
  | "keys_revoke";

export type AllowedUpstream =
  | { upstreamPath: string; kind: UpstreamKind }
  | { errorStatus: 404 | 405 };

const MAX_LOGIN_BODY_BYTES = 4_096;
const MAX_PROXY_BODY_BYTES = 1_048_576; // 1 MiB matching Go decodeStrictJSON
const LOGIN_TIMEOUT_MS = 10_000;
const PROXY_TIMEOUT_MS = 15_000;
const KEY_ID_PATTERN = /^[A-Za-z0-9._-]{1,128}$/;

export interface ProxyDeps {
  fetchImpl?: typeof fetch;
  gatewayBaseUrl?: string;
  sessionSecret?: Uint8Array;
  nowMs?: number;
}

function baseHeaders(requestId: string): Headers {
  const headers = new Headers();
  headers.set("Cache-Control", "no-store, private");
  headers.set("Pragma", "no-cache");
  headers.set("X-Request-Id", requestId);
  return headers;
}

function sanitizeRequestId(raw: string | null): string {
  if (raw) {
    const trimmed = raw.trim();
    if (/^[A-Za-z0-9._-]{1,128}$/.test(trimmed)) {
      return trimmed;
    }
  }
  return crypto.randomUUID();
}

function jsonResponse(
  body: unknown,
  status: number,
  requestId: string,
  extraHeaders?: Record<string, string>
): Response {
  const headers = baseHeaders(requestId);
  headers.set("Content-Type", "application/json; charset=utf-8");
  if (extraHeaders) {
    for (const [k, v] of Object.entries(extraHeaders)) {
      headers.set(k, v);
    }
  }
  return new Response(JSON.stringify(body), { status, headers });
}

function errorResponse(
  status: number,
  code: string,
  message: string,
  requestId: string,
  extraHeaders?: Record<string, string>
): Response {
  return jsonResponse(
    {
      error: {
        type: status >= 500 ? "server_error" : "invalid_request_error",
        code,
        message,
      },
    },
    status,
    requestId,
    extraHeaders
  );
}

/**
 * Blocks cross-origin and same-site port/subdomain CSRF on state-changing POST routes.
 * Validates Origin host when present and requires X-TokenGate-CSRF: 1 or JSON Content-Type.
 */
export function verifySameOriginRequest(req: Request): boolean {
  const origin = req.headers.get("origin")?.trim();
  if (origin) {
    try {
      const originUrl = new URL(origin);
      const reqUrl = new URL(req.url);
      const expectedHost = (
        req.headers.get("x-forwarded-host")?.split(",")[0]?.trim() ||
        req.headers.get("host")?.trim() ||
        reqUrl.host
      ).toLowerCase();
      if (originUrl.host.toLowerCase() !== expectedHost) {
        return false;
      }
      const fwdProto = req.headers
        .get("x-forwarded-proto")
        ?.split(",")[0]
        ?.trim()
        .toLowerCase();
      const expectedProto = fwdProto ? `${fwdProto}:` : reqUrl.protocol;
      if (originUrl.protocol !== expectedProto) {
        return false;
      }
    } catch {
      return false;
    }
  }

  const csrfHeader = req.headers.get("x-tokengate-csrf");
  const contentType = req.headers.get("content-type")?.toLowerCase() ?? "";
  return csrfHeader === "1" || contentType.includes("application/json");
}

export async function readBoundedText(
  req: Request,
  maxBytes: number
): Promise<{ ok: true; text: string } | { ok: false; status: 413; error: string }> {
  const contentLen = req.headers.get("content-length");
  if (contentLen) {
    const parsed = Number.parseInt(contentLen, 10);
    if (Number.isFinite(parsed) && parsed > maxBytes) {
      return { ok: false, status: 413, error: `request body exceeds ${maxBytes} byte limit` };
    }
  }

  const reader = req.body?.getReader();
  if (!reader) {
    return { ok: true, text: "" };
  }

  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value) continue;
      total += value.byteLength;
      if (total > maxBytes) {
        await reader.cancel();
        return { ok: false, status: 413, error: `request body exceeds ${maxBytes} byte limit` };
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }

  const merged = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return { ok: true, text: new TextDecoder().decode(merged) };
}

export async function readBoundedJSON(
  req: Request,
  maxBytes: number
): Promise<
  { ok: true; value: unknown } | { ok: false; status: 400 | 413; error: string }
> {
  const res = await readBoundedText(req, maxBytes);
  if (!res.ok) {
    return res;
  }
  if (res.text.trim().length === 0) {
    return { ok: false, status: 400, error: "request body must be valid JSON" };
  }
  try {
    return { ok: true, value: JSON.parse(res.text) };
  } catch {
    return { ok: false, status: 400, error: "request body must be valid JSON" };
  }
}

export function resolveAllowedUpstream(
  method: string,
  pathSegments: string[]
): AllowedUpstream {
  const upperMethod = method.toUpperCase();
  if (pathSegments.length === 0) {
    return { errorStatus: 404 };
  }

  // Explicitly reject dot segments and empty segments anywhere in path.
  for (const seg of pathSegments) {
    if (!seg || seg === "." || seg === "..") {
      return { errorStatus: 404 };
    }
  }

  if (
    pathSegments.length === 2 &&
    pathSegments[0] === "metrics" &&
    pathSegments[1] === "overview"
  ) {
    if (upperMethod === "GET") {
      return { upstreamPath: "/admin/metrics/overview", kind: "overview" };
    }
    return { errorStatus: 405 };
  }

  if (pathSegments.length === 1 && pathSegments[0] === "logs") {
    if (upperMethod === "GET") {
      return { upstreamPath: "/admin/logs", kind: "logs" };
    }
    return { errorStatus: 405 };
  }

  if (pathSegments.length === 1 && pathSegments[0] === "routes") {
    if (upperMethod === "GET") {
      return { upstreamPath: "/admin/routes", kind: "routes" };
    }
    return { errorStatus: 405 };
  }

  if (pathSegments.length === 1 && pathSegments[0] === "keys") {
    if (upperMethod === "GET") {
      return { upstreamPath: "/admin/keys", kind: "keys_list" };
    }
    if (upperMethod === "POST") {
      return { upstreamPath: "/admin/keys", kind: "keys_create" };
    }
    return { errorStatus: 405 };
  }

  if (
    pathSegments.length === 3 &&
    pathSegments[0] === "keys" &&
    pathSegments[2] === "revoke"
  ) {
    const id = pathSegments[1];
    if (id === "." || id === ".." || !KEY_ID_PATTERN.test(id)) {
      return { errorStatus: 404 };
    }
    if (upperMethod === "POST") {
      return {
        upstreamPath: `/admin/keys/${encodeURIComponent(id)}/revoke`,
        kind: "keys_revoke",
      };
    }
    return { errorStatus: 405 };
  }

  return { errorStatus: 404 };
}

export function buildUpstreamHeaders(
  req: Request,
  apiKey: string,
  hasBody: boolean,
  requestId: string
): Headers {
  const out = new Headers();
  out.set("Authorization", `Bearer ${apiKey}`);
  out.set("Accept", "application/json");
  out.set("X-Request-Id", sanitizeRequestId(req.headers.get("x-request-id") ?? requestId));
  if (hasBody) {
    out.set("Content-Type", "application/json");
  }
  return out;
}

function sanitizeByKind(kind: UpstreamKind, raw: unknown): unknown {
  switch (kind) {
    case "overview":
      return sanitizeOverviewResult(raw);
    case "logs":
      return sanitizeLogsPage(raw);
    case "routes":
      return sanitizeRoutesResponse(raw);
    case "keys_list":
      return sanitizeKeysListResponse(raw);
    case "keys_create":
      return sanitizeCreateKeyResponse(raw);
    case "keys_revoke":
      return sanitizeKeyRecord(raw);
  }
}

export async function handleLoginRequest(
  req: Request,
  deps: ProxyDeps = {}
): Promise<Response> {
  const requestId = sanitizeRequestId(req.headers.get("x-request-id"));
  const secure = shouldUseSecureCookie(req);

  if (!verifySameOriginRequest(req)) {
    return errorResponse(403, "csrf_rejected", "cross-origin request denied", requestId);
  }

  const parsedBody = await readBoundedJSON(req, MAX_LOGIN_BODY_BYTES);
  if (!parsedBody.ok) {
    return errorResponse(
      parsedBody.status,
      parsedBody.status === 413 ? "request_too_large" : "invalid_request",
      parsedBody.error,
      requestId
    );
  }

  const rawObj =
    parsedBody.value && typeof parsedBody.value === "object"
      ? (parsedBody.value as Record<string, unknown>)
      : {};
  const apiKey = typeof rawObj.apiKey === "string" ? rawObj.apiKey.trim() : "";
  if (!apiKey) {
    return errorResponse(400, "invalid_request", "Admin API key is required", requestId);
  }

  const fetchImpl = deps.fetchImpl ?? fetch;
  let gatewayBaseUrl: string;
  try {
    gatewayBaseUrl = deps.gatewayBaseUrl ?? getGatewayBaseUrl();
  } catch (err) {
    return errorResponse(
      503,
      "gateway_unavailable",
      err instanceof Error ? err.message : "Gateway configuration error",
      requestId
    );
  }

  let upstreamResp: Response;
  try {
    upstreamResp = await fetchImpl(`${gatewayBaseUrl}/admin/routes`, {
      method: "GET",
      headers: buildUpstreamHeaders(req, apiKey, false, requestId),
      signal: AbortSignal.timeout(LOGIN_TIMEOUT_MS),
      cache: "no-store",
    });
  } catch {
    return errorResponse(
      503,
      "gateway_unavailable",
      "Gateway unavailable. Check GATEWAY_INTERNAL_URL and try again.",
      requestId
    );
  }

  const upstreamReqId = sanitizeRequestId(upstreamResp.headers.get("x-request-id") ?? requestId);

  if (upstreamResp.status === 401) {
    return errorResponse(
      401,
      "invalid_admin_key",
      "Invalid admin API key",
      upstreamReqId
    );
  }

  if (upstreamResp.status >= 500) {
    return errorResponse(
      503,
      "gateway_unavailable",
      "Gateway unavailable. Please try again shortly.",
      upstreamReqId
    );
  }

  if (upstreamResp.status !== 200) {
    return errorResponse(
      502,
      "upstream_error",
      "Unexpected response from gateway during authentication",
      upstreamReqId
    );
  }

  const token = await sealSession(apiKey, deps.nowMs, deps.sessionSecret);
  return jsonResponse({ authenticated: true }, 200, upstreamReqId, {
    "Set-Cookie": buildSessionCookieHeader(token, secure),
  });
}

export async function handleLogoutRequest(req: Request): Promise<Response> {
  const requestId = sanitizeRequestId(req.headers.get("x-request-id"));
  const secure = shouldUseSecureCookie(req);

  if (!verifySameOriginRequest(req)) {
    return errorResponse(403, "csrf_rejected", "cross-origin request denied", requestId);
  }

  return jsonResponse({ authenticated: false }, 200, requestId, {
    "Set-Cookie": buildClearSessionCookieHeader(secure),
  });
}

export async function proxyAdminRequest(
  req: Request,
  pathSegments: string[],
  deps: ProxyDeps = {}
): Promise<Response> {
  const requestId = sanitizeRequestId(req.headers.get("x-request-id"));
  const secure = shouldUseSecureCookie(req);

  // 1. Validate session cookie first (fail closed with 401 + clear cookie)
  const rawToken = extractCookieValue(req.headers.get("cookie"));
  const session = await unsealSession(rawToken, deps.nowMs, deps.sessionSecret);
  if (!session) {
    return errorResponse(
      401,
      "authentication_required",
      "Authentication required",
      requestId,
      { "Set-Cookie": buildClearSessionCookieHeader(secure) }
    );
  }

  // 2. Validate allowlist & method
  const resolved = resolveAllowedUpstream(req.method, pathSegments);
  if ("errorStatus" in resolved) {
    return errorResponse(
      resolved.errorStatus,
      resolved.errorStatus === 405 ? "method_not_allowed" : "not_found",
      resolved.errorStatus === 405 ? "Method not allowed" : "Admin endpoint not found",
      requestId
    );
  }

  const isPost = req.method.toUpperCase() === "POST";

  // 3. CSRF same-origin validation on state-changing POST
  if (isPost && !verifySameOriginRequest(req)) {
    return errorResponse(403, "csrf_rejected", "cross-origin request denied", requestId);
  }

  // 4. Bounded body read on POST (1 MiB matching Go decodeStrictJSON)
  let bodyText: string | undefined;
  if (isPost) {
    const readRes = await readBoundedText(req, MAX_PROXY_BODY_BYTES);
    if (!readRes.ok) {
      return errorResponse(413, "request_too_large", readRes.error, requestId);
    }
    if (readRes.text.trim().length > 0) {
      bodyText = readRes.text;
    }
  }

  const fetchImpl = deps.fetchImpl ?? fetch;
  let gatewayBaseUrl: string;
  try {
    gatewayBaseUrl = deps.gatewayBaseUrl ?? getGatewayBaseUrl();
  } catch (err) {
    return errorResponse(
      503,
      "gateway_unavailable",
      err instanceof Error ? err.message : "Gateway configuration error",
      requestId
    );
  }

  const inboundUrl = new URL(req.url);
  const queryString = resolved.kind === "overview" || resolved.kind === "logs" || resolved.kind === "keys_list"
    ? inboundUrl.search
    : "";
  const upstreamUrl = `${gatewayBaseUrl}${resolved.upstreamPath}${queryString}`;

  let upstreamResp: Response;
  try {
    upstreamResp = await fetchImpl(upstreamUrl, {
      method: req.method.toUpperCase(),
      headers: buildUpstreamHeaders(req, session.apiKey, bodyText !== undefined, requestId),
      body: bodyText,
      signal: AbortSignal.timeout(PROXY_TIMEOUT_MS),
      cache: "no-store",
    });
  } catch {
    return errorResponse(
      503,
      "gateway_unavailable",
      "Gateway unavailable. Please retry shortly.",
      requestId
    );
  }

  const upstreamReqId = sanitizeRequestId(upstreamResp.headers.get("x-request-id") ?? requestId);

  if (upstreamResp.status === 401) {
    return errorResponse(
      401,
      "invalid_admin_key",
      "Session expired or admin API key rejected",
      upstreamReqId,
      { "Set-Cookie": buildClearSessionCookieHeader(secure) }
    );
  }

  const rawText = await upstreamResp.text();
  let parsed: unknown;
  try {
    parsed = rawText.length > 0 ? JSON.parse(rawText) : {};
  } catch {
    return errorResponse(
      502,
      "invalid_upstream_response",
      "Gateway returned an invalid JSON response",
      upstreamReqId
    );
  }

  if (upstreamResp.status === 200 || upstreamResp.status === 201) {
    return jsonResponse(
      sanitizeByKind(resolved.kind, parsed),
      upstreamResp.status,
      upstreamReqId
    );
  }

  return jsonResponse(parsed, upstreamResp.status, upstreamReqId);
}
