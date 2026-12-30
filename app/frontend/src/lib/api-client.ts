export class ApiError extends Error {
  status: number;
  code: string;
  requestId: string;

  constructor(status: number, code: string, message: string, requestId = "") {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.requestId = requestId;
  }
}

type UnauthorizedHandler = () => void;

let globalUnauthorizedHandler: UnauthorizedHandler | null = null;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  globalUnauthorizedHandler = handler;
}

export interface ApiFetchOptions extends RequestInit {
  onUnauthorized?: UnauthorizedHandler;
}

export async function apiFetch<T>(
  url: string,
  init: ApiFetchOptions = {}
): Promise<{ data: T; requestId: string }> {
  const { onUnauthorized, headers: inputHeaders, method, ...rest } = init;
  const headers = new Headers(inputHeaders);
  const upperMethod = (method ?? "GET").toUpperCase();
  headers.set("Accept", "application/json");
  headers.set("X-TokenGate-CSRF", "1");
  if (upperMethod === "POST" && rest.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  const resp = await fetch(url, {
    ...rest,
    method: upperMethod,
    headers,
    cache: "no-store",
    credentials: "same-origin",
  });

  const requestId = resp.headers.get("x-request-id") ?? "";
  let parsed: unknown = null;
  try {
    parsed = await resp.json();
  } catch {
    parsed = null;
  }

  if (resp.status === 401) {
    const handler = onUnauthorized ?? globalUnauthorizedHandler;
    if (handler) {
      handler();
    }
    const errObj =
      parsed && typeof parsed === "object" && "error" in parsed
        ? (parsed as { error?: { code?: string; message?: string } }).error
        : undefined;
    throw new ApiError(
      401,
      errObj?.code ?? "unauthorized",
      errObj?.message ?? "Authentication required",
      requestId
    );
  }

  if (!resp.ok) {
    const errObj =
      parsed && typeof parsed === "object" && "error" in parsed
        ? (parsed as { error?: { code?: string; message?: string } }).error
        : undefined;
    throw new ApiError(
      resp.status,
      errObj?.code ?? "request_failed",
      errObj?.message ?? `Request failed with status ${resp.status}`,
      requestId
    );
  }

  return { data: parsed as T, requestId };
}
