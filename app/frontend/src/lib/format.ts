import type { LogsFilters } from "./types";

export function formatUSD(value: number, maxDigits = 4): string {
  const safe = Number.isFinite(value) ? value : 0;
  if (safe > 0 && safe < 0.0001) {
    return "<$0.0001";
  }
  return new Intl.NumberFormat("en-US", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: safe >= 1 ? 2 : 4,
    maximumFractionDigits: safe >= 1 ? 2 : maxDigits,
  }).format(safe);
}

export function formatMicroUSD(micro: number | null | undefined): string {
  if (micro === null || micro === undefined) return "Unlimited";
  return formatUSD(micro / 1_000_000, 4);
}

export function usdToMicroUSD(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const parsed = Number(trimmed);
  if (!Number.isFinite(parsed) || parsed <= 0) return null;
  return Math.round(parsed * 1_000_000);
}

export function formatCompactNumber(value: number): string {
  const safe = Number.isFinite(value) ? value : 0;
  return new Intl.NumberFormat("en-US", {
    notation: "compact",
    maximumFractionDigits: safe >= 1000 ? 1 : 0,
  }).format(safe);
}

export function formatNumber(value: number): string {
  const safe = Number.isFinite(value) ? value : 0;
  return new Intl.NumberFormat("en-US").format(safe);
}

export function formatLatency(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "—";
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)}s`;
  return `${Math.round(ms)}ms`;
}

export function formatRatePct(rate: number): string {
  const safe = Number.isFinite(rate) ? rate : 0;
  return `${(safe * 100).toFixed(2)}%`;
}

export function formatTimestamp(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString("en-US", {
    month: "short",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

export function formatBucketLabel(iso: string, interval: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  if (interval === "1d") {
    return d.toLocaleDateString("en-US", { month: "short", day: "numeric" });
  }
  return d.toLocaleTimeString("en-US", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

export function buildLogsQueryString(filters: LogsFilters): string {
  const params = new URLSearchParams();
  if (filters.limit !== undefined) params.set("limit", String(filters.limit));
  if (filters.offset !== undefined) params.set("offset", String(filters.offset));
  const pairs: Array<[string, string | undefined]> = [
    ["api_key_id", filters.api_key_id],
    ["provider", filters.provider],
    ["model", filters.model],
    ["status", filters.status],
    ["pii_action", filters.pii_action],
    ["request_id", filters.request_id],
  ];
  for (const [k, v] of pairs) {
    const trimmed = v?.trim();
    if (trimmed) params.set(k, trimmed);
  }
  return params.toString();
}
