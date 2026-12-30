"use client";

import { RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, apiFetch } from "@/lib/api-client";
import {
  formatCompactTokens,
  formatCostUSD,
  formatDurationMs,
  formatInteger,
  formatPct,
  formatRatePct,
} from "@/lib/format";
import type { OverviewResult } from "@/lib/types";
import { AutoRefreshToggle } from "./AutoRefreshToggle";
import { BreakdownBarList, TimeseriesChart } from "./Charts";
import { EmptyState, ErrorBanner, LoadingSkeleton } from "./StateBlocks";
import styles from "./OverviewClient.module.css";

export type WindowPreset = "24h" | "7d" | "30d";
const WINDOW_OPTIONS: WindowPreset[] = ["24h", "7d", "30d"];

function budgetTone(pct: number): string {
  if (pct >= 100) return "var(--danger)";
  if (pct >= 80) return "var(--warning)";
  return "var(--accent)";
}

export function OverviewClient({
  extraControls,
  externalRefreshToken = 0,
}: {
  extraControls?: React.ReactNode;
  externalRefreshToken?: number;
}) {
  const [windowPreset, setWindowPreset] = useState<WindowPreset>("24h");
  const [autoRefresh, setAutoRefresh] = useState(false);
  const [data, setData] = useState<OverviewResult | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<{ message: string; requestId?: string } | null>(null);
  const requestSeqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  const loadOverview = useCallback(async (preset: WindowPreset) => {
    const seq = ++requestSeqRef.current;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;

    setLoading(true);
    setError(null);
    try {
      const { data: result } = await apiFetch<OverviewResult>(
        `/api/admin/metrics/overview?window=${encodeURIComponent(preset)}`,
        { signal: controller.signal }
      );
      if (seq !== requestSeqRef.current) return;
      setData(result);
    } catch (err) {
      if (seq !== requestSeqRef.current) return;
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (err instanceof ApiError) {
        if (err.status === 401) return;
        setError({ message: err.message, requestId: err.requestId });
      } else {
        setError({ message: "Network error while loading metrics overview." });
      }
    } finally {
      if (seq === requestSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    void loadOverview(windowPreset);
    return () => {
      abortRef.current?.abort();
    };
  }, [windowPreset, externalRefreshToken, loadOverview]);

  const summary = data?.summary;
  const budget = summary?.budget_summary;
  const utilPct =
    budget && Number.isFinite(budget.utilization_pct) ? budget.utilization_pct : 0;

  return (
    <section>
      <div className="pageHeader">
        <div>
          <h1 className="pageTitle">Overview</h1>
          <p className="pageSubtitle">
            Request volume, error and fallback rates, latency percentiles, and monthly spend.
          </p>
        </div>
        <div className="toolbar">
          <div className="segmented" role="group" aria-label="Time window">
            {WINDOW_OPTIONS.map((preset) => (
              <button
                key={preset}
                type="button"
                aria-pressed={windowPreset === preset}
                className={`segmentBtn ${windowPreset === preset ? "segmentBtnActive" : ""}`}
                onClick={() => setWindowPreset(preset)}
              >
                {preset}
              </button>
            ))}
          </div>
          <AutoRefreshToggle
            enabled={autoRefresh}
            onToggle={setAutoRefresh}
            onTick={() => void loadOverview(windowPreset)}
          />
          {extraControls}
          <button
            type="button"
            className="btn btnSm"
            onClick={() => void loadOverview(windowPreset)}
            disabled={loading}
          >
            <RefreshCw size={14} aria-hidden="true" />
            Refresh
          </button>
        </div>
      </div>

      {error ? (
        <div style={{ marginBottom: "1.25rem" }}>
          <ErrorBanner
            title="Failed to load overview metrics"
            message={error.message}
            requestId={error.requestId}
            onRetry={() => void loadOverview(windowPreset)}
          />
        </div>
      ) : null}

      {loading && !data ? (
        <div className="card">
          <div className="cardBody">
            <LoadingSkeleton rows={6} />
          </div>
        </div>
      ) : data && summary && budget ? (
        <>
          <div className={styles.kpiGrid}>
            <div className={styles.kpiCard} data-testid="kpi-total-requests">
              <span className={styles.kpiLabel}>Total Requests</span>
              <span className={`mono ${styles.kpiValue}`}>
                {formatInteger(summary.total_requests)}
              </span>
              <span className={styles.kpiMeta}>
                Window: {data.window.preset ?? windowPreset}
              </span>
            </div>

            <div className={styles.kpiCard}>
              <span className={styles.kpiLabel}>Error Rate</span>
              <span className={`mono ${styles.kpiValue}`}>
                {formatRatePct(summary.error_rate)}
              </span>
              <span className={styles.kpiMeta}>
                {formatInteger(summary.error_count)} errors
              </span>
            </div>

            <div className={styles.kpiCard}>
              <span className={styles.kpiLabel}>Fallback Rate</span>
              <span className={`mono ${styles.kpiValue}`}>
                {formatRatePct(summary.fallback_rate)}
              </span>
              <span className={styles.kpiMeta}>
                {formatInteger(summary.fallback_count)} fallback requests
              </span>
            </div>

            <div className={styles.kpiCard}>
              <span className={styles.kpiLabel}>Latency P50 / P95</span>
              <span className={`mono ${styles.kpiValue}`}>
                {formatDurationMs(summary.latency_p50_ms)} /{" "}
                {formatDurationMs(summary.latency_p95_ms)}
              </span>
              <span className={styles.kpiMeta}>End-to-end gateway duration</span>
            </div>

            <div className={styles.kpiCard}>
              <span className={styles.kpiLabel}>Total Tokens</span>
              <span className={`mono ${styles.kpiValue}`}>
                {formatCompactTokens(summary.total_tokens)}
              </span>
              <span className={styles.kpiMeta}>
                {formatCompactTokens(summary.prompt_tokens)} in ·{" "}
                {formatCompactTokens(summary.completion_tokens)} out
              </span>
            </div>

            <div className={styles.kpiCard}>
              <span className={styles.kpiLabel}>Window Cost</span>
              <span className={`mono ${styles.kpiValue}`}>
                {formatCostUSD(summary.total_cost_usd)}
              </span>
              <span className="mono" style={{ fontSize: "0.75rem", color: "var(--text-muted)" }}>
                {formatInteger(summary.total_cost_micro_usd)} micro-USD
              </span>
            </div>

            <div className={styles.kpiCard} style={{ gridColumn: "span 2" }}>
              <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: "0.75rem" }}>
                <span className={styles.kpiLabel}>
                  Monthly Spend vs. Budget ({budget.billing_month || "current"})
                </span>
                <span className="mono" style={{ fontSize: "0.85rem", fontWeight: 600 }}>
                  {formatPct(utilPct)}
                </span>
              </div>
              <span className={`mono ${styles.kpiValue}`}>
                {formatCostUSD(budget.total_spent_usd)}{" "}
                <span style={{ fontSize: "0.95rem", color: "var(--text-muted)", fontWeight: 400 }}>
                  / {formatCostUSD(budget.total_budget_usd)}
                </span>
              </span>
              <div
                className={styles.budgetBarTrack}
                role="progressbar"
                aria-valuenow={Math.round(Math.max(0, Math.min(100, utilPct)))}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-label="Monthly budget utilization"
              >
                <div
                  className={styles.budgetBarFill}
                  style={{
                    width: `${Math.max(0, Math.min(100, utilPct))}%`,
                    background: budgetTone(utilPct),
                  }}
                />
              </div>
              <span className={styles.kpiMeta}>
                {formatInteger(budget.active_keys_with_budget)} active keys with budget caps
              </span>
            </div>
          </div>

          {summary.total_requests === 0 ? (
            <div className="card">
              <EmptyState
                title="No telemetry recorded in this window"
                description="Send requests through POST /v1/chat/completions or widen the time window to see traffic charts and breakdowns."
              />
            </div>
          ) : (
            <>
              <div className="card">
                <div className="cardHeader">
                  <h2 className="cardTitle">Traffic & Performance Timeseries</h2>
                </div>
                <div className="cardBody">
                  <TimeseriesChart
                    buckets={data.timeseries}
                    interval={data.window.bucket_interval}
                  />
                </div>
              </div>

              <div className={styles.breakdownGrid}>
                <div className="card">
                  <div className="cardHeader">
                    <h2 className="cardTitle">By Provider</h2>
                  </div>
                  <div className="cardBody">
                    <BreakdownBarList
                      items={data.breakdowns.by_provider.map((p) => ({
                        label: p.provider || "unknown",
                        value: p.requests,
                        secondary: `${formatInteger(p.requests)} req · ${formatCostUSD(p.cost_usd)} · P95 ${formatDurationMs(p.latency_p95_ms)}`,
                        toneColor: "var(--accent)",
                      }))}
                    />
                  </div>
                </div>

                <div className="card">
                  <div className="cardHeader">
                    <h2 className="cardTitle">By Model</h2>
                  </div>
                  <div className="cardBody">
                    <BreakdownBarList
                      items={data.breakdowns.by_model.map((m) => ({
                        label: m.model || "unknown",
                        value: m.requests,
                        secondary: `${formatInteger(m.requests)} req · ${formatCompactTokens(m.total_tokens)} tok · ${formatCostUSD(m.cost_usd)}`,
                        toneColor: "var(--info)",
                      }))}
                    />
                  </div>
                </div>

                <div className="card">
                  <div className="cardHeader">
                    <h2 className="cardTitle">By HTTP Status</h2>
                  </div>
                  <div className="cardBody">
                    <BreakdownBarList
                      items={data.breakdowns.by_status.map((s) => ({
                        label: `${s.status_code} (${s.status_class})`,
                        value: s.requests,
                        secondary: `${formatInteger(s.requests)} req`,
                        toneColor:
                          s.status_code >= 500
                            ? "var(--danger)"
                            : s.status_code >= 400
                              ? "var(--warning)"
                              : "var(--accent)",
                      }))}
                    />
                  </div>
                </div>
              </div>
            </>
          )}
        </>
      ) : null}
    </section>
  );
}
