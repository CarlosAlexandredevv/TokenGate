export function formatCostUSD(usd: number | null | undefined): string {
  if (usd === null || usd === undefined || !Number.isFinite(usd)) {
    return "$0.00";
  }
  if (usd === 0) {
    return "$0.00";
  }
  const abs = Math.abs(usd);
  if (abs < 0.01) {
    return `$${usd.toFixed(6).replace(/0+$/, "").replace(/\.$/, ".00")}`;
  }
  if (abs < 1) {
    return `$${usd.toFixed(4).replace(/0+$/, "")}`;
  }
  return `$${usd.toFixed(2)}`;
}

export function formatMicroUSDAsUSD(microUSD: number | null | undefined): string {
  if (microUSD === null || microUSD === undefined || !Number.isFinite(microUSD)) {
    return "—";
  }
  return formatCostUSD(microUSD / 1_000_000);
}

export function formatRatePct(rate: number | null | undefined): string {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) {
    return "0.00%";
  }
  return `${(rate * 100).toFixed(2)}%`;
}

export function formatPct(pct: number | null | undefined): string {
  if (pct === null || pct === undefined || !Number.isFinite(pct)) {
    return "0.00%";
  }
  return `${pct.toFixed(2)}%`;
}

export function formatDurationMs(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) {
    return "—";
  }
  if (ms >= 10_000) {
    return `${(ms / 1000).toFixed(1)}s`;
  }
  return `${Math.round(ms)} ms`;
}

export function formatCompactTokens(tokens: number | null | undefined): string {
  if (tokens === null || tokens === undefined || !Number.isFinite(tokens) || tokens <= 0) {
    return "0";
  }
  if (tokens >= 1_000_000) {
    return `${(tokens / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
  }
  if (tokens >= 1_000) {
    return `${(tokens / 1_000).toFixed(1).replace(/\.0$/, "")}K`;
  }
  return String(Math.round(tokens));
}

export function formatInteger(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) {
    return "0";
  }
  return new Intl.NumberFormat("en-US").format(Math.round(n));
}

export function formatTimestamp(iso: string | null | undefined): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toISOString().replace("T", " ").slice(0, 19) + " UTC";
}

export function formatShortBucketTime(iso: string, interval: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  const mm = String(date.getUTCMonth() + 1).padStart(2, "0");
  const dd = String(date.getUTCDate()).padStart(2, "0");
  const hh = String(date.getUTCHours()).padStart(2, "0");
  const min = String(date.getUTCMinutes()).padStart(2, "0");
  if (interval === "1d") {
    return `${mm}/${dd}`;
  }
  if (interval === "6h") {
    return `${mm}/${dd} ${hh}h`;
  }
  return `${hh}:${min}`;
}
