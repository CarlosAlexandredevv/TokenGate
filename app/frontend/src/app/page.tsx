"use client";

import { useCallback, useEffect, useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowLeftRight,
  Clock,
  DollarSign,
  RefreshCw,
} from "lucide-react";
import { fetchOverview, GatewayApiError } from "@/lib/api";
import { getDemoOverview } from "@/lib/demo-data";
import {
  formatCompactNumber,
  formatLatency,
  formatNumber,
  formatRatePct,
  formatUSD,
} from "@/lib/format";
import { useSession } from "@/lib/session";
import type { OverviewPreset, OverviewResult } from "@/lib/types";
import { LatencyBarChart, TimeseriesVolumeChart } from "@/components/Charts";
import { StatusCodeBadge } from "@/components/StatusBadge";

const PRESETS: OverviewPreset[] = ["24h", "7d", "30d"];

export default function OverviewPage() {
  const { gatewayUrl, adminApiKey, demoMode, hydrated, setSettingsOpen, setDemoMode } =
    useSession();
  const [preset, setPreset] = useState<OverviewPreset>("24h");
  const [data, setData] = useState<OverviewResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<{ status: number; message: string } | null>(null);

  const load = useCallback(async () => {
    if (!hydrated) return;
    if (demoMode) {
      setError(null);
      setData(getDemoOverview(preset));
      return;
    }
    if (!adminApiKey) {
      setData(null);
      setError(null);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const res = await fetchOverview(gatewayUrl, adminApiKey, preset);
      setData(res);
    } catch (err) {
      setData(null);
      if (err instanceof GatewayApiError) {
        setError({ status: err.status, message: err.message });
      } else {
        setError({ status: 0, message: "Failed to load overview metrics." });
      }
    } finally {
      setLoading(false);
    }
  }, [hydrated, demoMode, gatewayUrl, adminApiKey, preset]);

  useEffect(() => {
    void load();
  }, [load]);

  const budget = data?.summary.budget_summary;
  const budgetPct = Math.min(100, Math.max(0, budget?.utilization_pct ?? 0));
  const budgetBarClass =
    budgetPct >= 100 ? "err" : budgetPct >= 80 ? "warn" : "ok";

  return (
    <>
      <div className="page-header">
        <div>
          <h1 className="page-title">Overview</h1>
          <p className="page-subtitle">
            Traffic health, spend governance, latency percentiles, and fallback rates.
          </p>
        </div>

        <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
          <div className="segmented" role="group" aria-label="Time window">
            {PRESETS.map((p) => (
              <button
                key={p}
                type="button"
                className={preset === p ? "active" : ""}
                onClick={() => setPreset(p)}
              >
                {p}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void load()}
            disabled={loading}
          >
            <RefreshCw size={14} />
            <span>Refresh</span>
          </button>
        </div>
      </div>

      {!demoMode && !adminApiKey && (
        <div className="card empty-state">
          <Activity size={28} color="var(--accent)" />
          <div style={{ fontSize: 15, fontWeight: 600, color: "var(--text-primary)" }}>
            Connect to TokenGate to view live metrics
          </div>
          <p style={{ margin: 0, maxWidth: 460, fontSize: 13 }}>
            Enter your Gateway URL and <code className="mono">ADMIN_API_KEY</code>{" "}
            to query <code className="mono">/admin/metrics/overview</code>, or
            enable Demo Preview to explore the dashboard with sample data.
          </p>
          <div style={{ display: "flex", gap: 10, marginTop: 6 }}>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => setSettingsOpen(true)}
            >
              Configure Connection
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => setDemoMode(true)}
            >
              Enable Demo Preview
            </button>
          </div>
        </div>
      )}

      {error && (
        <div className="banner banner-err" role="alert">
          <span>
            <strong>HTTP {error.status || "ERR"}:</strong> {error.message}
          </span>
          <div style={{ display: "flex", gap: 8 }}>
            <button type="button" className="btn btn-sm" onClick={() => setSettingsOpen(true)}>
              Credentials
            </button>
            <button type="button" className="btn btn-sm" onClick={() => void load()}>
              Retry
            </button>
          </div>
        </div>
      )}

      {data && (
        <>
          <div className="kpi-grid">
            <div className="kpi-card">
              <div className="kpi-label">
                <span>Total Requests</span>
                <Activity size={14} color="var(--accent)" />
              </div>
              <div className="kpi-value">
                {formatCompactNumber(data.summary.total_requests)}
              </div>
              <div className="kpi-sub tabular">
                {formatNumber(data.summary.total_tokens)} tokens processed
              </div>
            </div>

            <div className="kpi-card">
              <div className="kpi-label">
                <span>Spend ({preset})</span>
                <DollarSign size={14} color="var(--ok)" />
              </div>
              <div className="kpi-value">
                {formatUSD(data.summary.total_cost_usd, 2)}
              </div>
              <div className="kpi-sub tabular">
                {budget && budget.total_budget_micro_usd > 0
                  ? `${formatUSD(budget.total_spent_usd, 2)} / ${formatUSD(budget.total_budget_usd, 0)} monthly (${budget.billing_month})`
                  : "No monthly budget caps configured"}
              </div>
            </div>

            <div className="kpi-card">
              <div className="kpi-label">
                <span>Error / Fallback Rate</span>
                <AlertTriangle size={14} color="var(--warn)" />
              </div>
              <div className="kpi-value">
                {formatRatePct(data.summary.error_rate)}
              </div>
              <div className="kpi-sub tabular" style={{ display: "flex", alignItems: "center", gap: 5 }}>
                <ArrowLeftRight size={12} />
                {formatRatePct(data.summary.fallback_rate)} fallback (
                {formatNumber(data.summary.fallback_count)})
              </div>
            </div>

            <div className="kpi-card">
              <div className="kpi-label">
                <span>Latency P95</span>
                <Clock size={14} color="var(--info)" />
              </div>
              <div className="kpi-value">
                {formatLatency(data.summary.latency_p95_ms)}
              </div>
              <div className="kpi-sub tabular">
                P50: {formatLatency(data.summary.latency_p50_ms)} · Target &lt; 30ms
              </div>
            </div>
          </div>

          {budget && budget.total_budget_micro_usd > 0 && (
            <div className="card" style={{ padding: "14px 18px" }}>
              <div className="breakdown-top" style={{ marginBottom: 8 }}>
                <span style={{ fontWeight: 600 }}>
                  Monthly Budget Utilization ({budget.billing_month})
                </span>
                <span className="tabular mono" style={{ fontSize: 12.5 }}>
                  {budget.utilization_pct.toFixed(1)}% ·{" "}
                  {budget.active_keys_with_budget} active capped key(s)
                </span>
              </div>
              <div className="progress-track">
                <div
                  className={`progress-fill ${budgetBarClass}`}
                  style={{ width: `${budgetPct}%` }}
                />
              </div>
            </div>
          )}

          <div className="grid-asymmetric">
            <div className="card">
              <div className="card-header">
                <h2 className="card-title">Request Volume & Resilience</h2>
                <span className="card-meta mono">
                  bucket: {data.window.bucket_interval}
                </span>
              </div>
              <TimeseriesVolumeChart
                data={data.timeseries}
                interval={data.window.bucket_interval}
              />
            </div>

            <div className="card">
              <div className="card-header">
                <h2 className="card-title">P95 Latency Trend</h2>
                <span className="card-meta">ms per bucket</span>
              </div>
              <LatencyBarChart
                data={data.timeseries}
                interval={data.window.bucket_interval}
              />
            </div>
          </div>

          <div className="grid-3">
            <div className="card">
              <div className="card-header">
                <h2 className="card-title">By Provider</h2>
                <span className="card-meta">requests & P95</span>
              </div>
              {data.breakdowns.by_provider.length === 0 ? (
                <div className="card-meta">No provider traffic yet.</div>
              ) : (
                <div className="breakdown-list">
                  {data.breakdowns.by_provider.map((item) => {
                    const pct =
                      data.summary.total_requests > 0
                        ? (item.requests / data.summary.total_requests) * 100
                        : 0;
                    return (
                      <div key={item.provider} className="breakdown-item">
                        <div className="breakdown-top">
                          <span className="mono" style={{ fontWeight: 550 }}>
                            {item.provider}
                          </span>
                          <span className="tabular" style={{ color: "var(--text-secondary)" }}>
                            {formatCompactNumber(item.requests)} ·{" "}
                            {formatLatency(item.latency_p95_ms)}
                          </span>
                        </div>
                        <div className="progress-track">
                          <div className="progress-fill" style={{ width: `${pct}%` }} />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            <div className="card">
              <div className="card-header">
                <h2 className="card-title">By Model</h2>
                <span className="card-meta">cost & tokens</span>
              </div>
              {data.breakdowns.by_model.length === 0 ? (
                <div className="card-meta">No model traffic yet.</div>
              ) : (
                <div className="breakdown-list">
                  {data.breakdowns.by_model.map((item) => {
                    const maxCost = Math.max(
                      0.0001,
                      ...data.breakdowns.by_model.map((m) => m.cost_usd),
                    );
                    const pct = (item.cost_usd / maxCost) * 100;
                    return (
                      <div key={item.model} className="breakdown-item">
                        <div className="breakdown-top">
                          <span className="mono" style={{ fontWeight: 550 }}>
                            {item.model}
                          </span>
                          <span className="tabular" style={{ color: "var(--text-secondary)" }}>
                            {formatUSD(item.cost_usd, 2)} ·{" "}
                            {formatCompactNumber(item.total_tokens)} tok
                          </span>
                        </div>
                        <div className="progress-track">
                          <div className="progress-fill ok" style={{ width: `${pct}%` }} />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>

            <div className="card">
              <div className="card-header">
                <h2 className="card-title">By HTTP Status</h2>
                <span className="card-meta">distribution</span>
              </div>
              {data.breakdowns.by_status.length === 0 ? (
                <div className="card-meta">No status entries yet.</div>
              ) : (
                <div className="breakdown-list">
                  {data.breakdowns.by_status.map((item) => {
                    const pct =
                      data.summary.total_requests > 0
                        ? (item.requests / data.summary.total_requests) * 100
                        : 0;
                    const cls =
                      item.status_code >= 500
                        ? "err"
                        : item.status_code >= 400
                          ? "warn"
                          : "ok";
                    return (
                      <div key={item.status_code} className="breakdown-item">
                        <div className="breakdown-top">
                          <StatusCodeBadge code={item.status_code} />
                          <span className="tabular" style={{ color: "var(--text-secondary)" }}>
                            {formatNumber(item.requests)} ({pct.toFixed(1)}%)
                          </span>
                        </div>
                        <div className="progress-track">
                          <div className={`progress-fill ${cls}`} style={{ width: `${pct}%` }} />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
        </>
      )}
    </>
  );
}
