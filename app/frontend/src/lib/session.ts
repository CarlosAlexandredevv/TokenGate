export const SESSION_COOKIE_NAME = "tg_admin_session";
export const SESSION_MAX_AGE_SECONDS = 28_800; // 8 hours
export const SESSION_MAX_AGE_MS = SESSION_MAX_AGE_SECONDS * 1000;

const DEV_SECRET_GLOBAL_KEY = "__tokengate_dev_session_secret__";
const DEV_WARNING_GLOBAL_KEY = "__tokengate_dev_session_secret_warned__";

const encoder = new TextEncoder();
const decoder = new TextDecoder();

export interface SessionPayload {
  apiKey: string;
  exp: number;
}

type GlobalWithDevSecret = typeof globalThis & {
  [DEV_SECRET_GLOBAL_KEY]?: Uint8Array;
  [DEV_WARNING_GLOBAL_KEY]?: boolean;
};

function toBase64Url(bytes: Uint8Array): string {
  let binary = "";
  for (let i = 0; i < bytes.length; i++) {
    binary += String.fromCharCode(bytes[i]);
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

function fromBase64Url(input: string): Uint8Array | null {
  if (!input || !/^[A-Za-z0-9\-_]+$/.test(input)) {
    return null;
  }
  const normalized = input.replace(/-/g, "+").replace(/_/g, "/");
  const padLen = (4 - (normalized.length % 4)) % 4;
  const padded = normalized + "=".repeat(padLen);
  try {
    const binary = atob(padded);
    const out = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) {
      out[i] = binary.charCodeAt(i);
    }
    return out;
  } catch {
    return null;
  }
}

function toArrayBuffer(bytes: Uint8Array): ArrayBuffer {
  const copy = new Uint8Array(bytes.byteLength);
  copy.set(bytes);
  return copy.buffer;
}

/**
 * Derives an exact 32-byte AES-256-GCM key via SHA-256.
 * In production, SESSION_SECRET must be at least 32 UTF-8 bytes or this throws.
 * In non-production dev without SESSION_SECRET, generates a process-local random secret.
 */
export async function getSessionSecretBytes(
  env: NodeJS.ProcessEnv = process.env
): Promise<Uint8Array> {
  const raw = env.SESSION_SECRET;
  if (raw !== undefined && raw.length > 0) {
    const rawBytes = encoder.encode(raw);
    if (env.NODE_ENV === "production" && rawBytes.byteLength < 32) {
      throw new Error("SESSION_SECRET must be at least 32 bytes in production");
    }
    if (rawBytes.byteLength < 32) {
      throw new Error("SESSION_SECRET must be at least 32 bytes");
    }
    const digest = await crypto.subtle.digest("SHA-256", toArrayBuffer(rawBytes));
    return new Uint8Array(digest);
  }

  if (env.NODE_ENV === "production") {
    throw new Error("SESSION_SECRET must be set (at least 32 bytes) in production");
  }

  const g = globalThis as GlobalWithDevSecret;
  if (!g[DEV_SECRET_GLOBAL_KEY]) {
    const randomBytes = new Uint8Array(32);
    crypto.getRandomValues(randomBytes);
    g[DEV_SECRET_GLOBAL_KEY] = randomBytes;
    if (!g[DEV_WARNING_GLOBAL_KEY]) {
      g[DEV_WARNING_GLOBAL_KEY] = true;
      console.warn(
        "[tokengate-dashboard] SESSION_SECRET is unset; using an ephemeral dev secret."
      );
    }
  }
  const digest = await crypto.subtle.digest(
    "SHA-256",
    toArrayBuffer(g[DEV_SECRET_GLOBAL_KEY])
  );
  return new Uint8Array(digest);
}

async function importAesKey(rawSecret: Uint8Array): Promise<CryptoKey> {
  const keyBytes =
    rawSecret.byteLength === 32
      ? rawSecret
      : new Uint8Array(
          await crypto.subtle.digest("SHA-256", toArrayBuffer(rawSecret))
        );
  return crypto.subtle.importKey(
    "raw",
    toArrayBuffer(keyBytes),
    { name: "AES-GCM" },
    false,
    ["encrypt", "decrypt"]
  );
}

export async function sealSession(
  apiKey: string,
  nowMs: number = Date.now(),
  secret?: Uint8Array
): Promise<string> {
  const trimmed = apiKey.trim();
  if (!trimmed) {
    throw new Error("cannot seal an empty api key");
  }
  const secretBytes = secret ?? (await getSessionSecretBytes());
  const key = await importAesKey(secretBytes);
  const iv = new Uint8Array(12);
  crypto.getRandomValues(iv);

  const payloadBytes = encoder.encode(
    JSON.stringify({ k: trimmed, exp: nowMs + SESSION_MAX_AGE_MS })
  );
  const ciphertext = new Uint8Array(
    await crypto.subtle.encrypt(
      { name: "AES-GCM", iv: toArrayBuffer(iv) },
      key,
      toArrayBuffer(payloadBytes)
    )
  );

  const combined = new Uint8Array(iv.byteLength + ciphertext.byteLength);
  combined.set(iv, 0);
  combined.set(ciphertext, iv.byteLength);
  return toBase64Url(combined);
}

export async function unsealSession(
  token: string | undefined | null,
  nowMs: number = Date.now(),
  secret?: Uint8Array
): Promise<SessionPayload | null> {
  if (!token) {
    return null;
  }
  const combined = fromBase64Url(token);
  // 12-byte IV + at least 16-byte GCM tag
  if (!combined || combined.byteLength < 29) {
    return null;
  }
  const iv = combined.subarray(0, 12);
  const ciphertext = combined.subarray(12);

  try {
    const secretBytes = secret ?? (await getSessionSecretBytes());
    const key = await importAesKey(secretBytes);
    const plaintext = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: toArrayBuffer(iv) },
      key,
      toArrayBuffer(ciphertext)
    );
    const parsed = JSON.parse(decoder.decode(plaintext)) as {
      k?: unknown;
      exp?: unknown;
    };
    if (
      typeof parsed.k !== "string" ||
      parsed.k.trim().length === 0 ||
      typeof parsed.exp !== "number" ||
      !Number.isFinite(parsed.exp)
    ) {
      return null;
    }
    if (nowMs >= parsed.exp) {
      return null;
    }
    return { apiKey: parsed.k, exp: parsed.exp };
  } catch {
    return null;
  }
}

export function extractCookieValue(
  cookieHeader: string | null,
  cookieName: string = SESSION_COOKIE_NAME
): string | null {
  if (!cookieHeader) {
    return null;
  }
  const parts = cookieHeader.split(";");
  for (const part of parts) {
    const eq = part.indexOf("=");
    if (eq === -1) continue;
    const name = part.slice(0, eq).trim();
    if (name === cookieName) {
      return part.slice(eq + 1).trim() || null;
    }
  }
  return null;
}

export function shouldUseSecureCookie(
  req: Request,
  env: NodeJS.ProcessEnv = process.env
): boolean {
  if (env.FORCE_SECURE_COOKIE === "true") {
    return true;
  }
  const fwdProto = req.headers.get("x-forwarded-proto")?.split(",")[0]?.trim().toLowerCase();
  if (fwdProto === "https") {
    return true;
  }
  try {
    const parsed = new URL(req.url);
    if (parsed.protocol === "https:") {
      return true;
    }
    const hostHeader =
      req.headers.get("x-forwarded-host")?.split(",")[0]?.trim() ||
      req.headers.get("host")?.trim() ||
      parsed.hostname;
    const hostname = hostHeader.startsWith("[")
      ? hostHeader.slice(1, hostHeader.indexOf("]") > 1 ? hostHeader.indexOf("]") : undefined).toLowerCase()
      : hostHeader.split(":")[0].toLowerCase();
    const isLocal = hostname === "localhost" || hostname === "127.0.0.1" || hostname === "::1";
    return env.NODE_ENV === "production" && !isLocal;
  } catch {
    return env.NODE_ENV === "production";
  }
}

export function buildSessionCookieHeader(token: string, secure: boolean): string {
  const attrs = [
    `${SESSION_COOKIE_NAME}=${token}`,
    "Path=/",
    "HttpOnly",
    "SameSite=Lax",
    `Max-Age=${SESSION_MAX_AGE_SECONDS}`,
  ];
  if (secure) {
    attrs.push("Secure");
  }
  return attrs.join("; ");
}

export function buildClearSessionCookieHeader(secure: boolean): string {
  const attrs = [
    `${SESSION_COOKIE_NAME}=`,
    "Path=/",
    "HttpOnly",
    "SameSite=Lax",
    "Max-Age=0",
  ];
  if (secure) {
    attrs.push("Secure");
  }
  return attrs.join("; ");
}
