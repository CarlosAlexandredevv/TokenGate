const DEFAULT_GATEWAY_URL = "http://localhost:8080";

export function getGatewayBaseUrl(env: NodeJS.ProcessEnv = process.env): string {
  const raw = env.GATEWAY_INTERNAL_URL?.trim();
  const value = raw && raw.length > 0 ? raw : DEFAULT_GATEWAY_URL;
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    throw new Error("GATEWAY_INTERNAL_URL must be a valid HTTP or HTTPS URL");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("GATEWAY_INTERNAL_URL must use http or https protocol");
  }
  return value.replace(/\/+$/, "");
}
