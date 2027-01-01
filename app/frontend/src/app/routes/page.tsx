"use client";

import { useCallback, useEffect, useState } from "react";
import { ArrowRight, GitFork, RefreshCw, ShieldCheck } from "lucide-react";
import { fetchRoutes, GatewayApiError } from "@/lib/api";
import { DEMO_ROUTES } from "@/lib/demo-data";
import { formatLatency } from "@/lib/format";
import { useSession } from "@/lib/session";
import type { AdminRoutesResponse } from "@/lib/types";
import { CircuitStateBadge } from "@/components/StatusBadge";

export default function RoutesPage() {
  const { gatewayUrl, adminApiKey, demoMode, hydrated, setSettingsOpen, setDemoMode } =
    useSession();
  const [data, setData] = useState<AdminRoutesResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<{ status: number; message: string } | null>(null);

  const load = useCallback(async () => {
    if (!hydrated) return;
    if (demoMode) {
      setError(null);
      setData(DEMO_ROUTES);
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
      const res = await fetchRoutes(gatewayUrl, adminApiKey);
      setData(res);
    } catch (err) {
      setData(null);
      if (err instanceof GatewayApiError) {
        setError({ status: err.status, message: err.message });
      } else {
        setError({ status: 0, message: "Failed to load routes and breaker states." });
      }
    } finally {
      setLoading(false);
    }
  }, [hydrated, demoMode, gatewayUrl, adminApiKey]);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <>
      <div className="page-header">
        <div>
          <h1 className="page-title">Routes & Circuit Breakers</h1>
          <p className="page-subtitle">
            Ordered fallback chains, sanitized upstream metadata, and live Redis circuit breaker states.
          </p>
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

      {!demoMode && !adminApiKey && (
        <div className="card empty-state">
          <GitFork size={28} color="var(--accent)" />
          <div style={{ fontSize: 15, fontWeight: 600, color: "var(--text-primary)" }}>
            Admin authentication required
          </div>
          <p style={{ margin: 0, maxWidth: 440, fontSize: 13 }}>
            Connect with your <code className="mono">ADMIN_API_KEY</code> to inspect{" "}
            <code className="mono">/admin/routes</code> or toggle Demo Preview.
          </p>
          <div style={{ display: "flex", gap: 10 }}>
            <button type="button" className="btn btn-primary" onClick={() => setSettingsOpen(true)}>
              Configure Connection
            </button>
            <button type="button" className="btn" onClick={() => setDemoMode(true)}>
              Demo Preview
            </button>
          </div>
        </div>
      )}

      {error && (
        <div className="banner banner-err" role="alert">
          <span>
            <strong>HTTP {error.status || "ERR"}:</strong> {error.message}
          </span>
          <button type="button" className="btn btn-sm" onClick={() => void load()}>
            Retry
          </button>
        </div>
      )}

      {data && (
        <>
          <div className="kpi-grid">
            <div className="kpi-card">
              <div className="kpi-label">Attempt Timeout</div>
              <div className="kpi-value">{formatLatency(data.attempt_timeout_ms)}</div>
              <div className="kpi-sub">Per-provider request deadline</div>
            </div>
            <div className="kpi-card">
              <div className="kpi-label">Failure Threshold</div>
              <div className="kpi-value">{data.circuit_breaker_config.failure_threshold}</div>
              <div className="kpi-sub">Consecutive failures to trip open</div>
            </div>
            <div className="kpi-card">
              <div className="kpi-label">Open Cooldown</div>
              <div className="kpi-value">
                {formatLatency(data.circuit_breaker_config.cooldown_ms)}
              </div>
              <div className="kpi-sub">Before transitioning to half-open</div>
            </div>
            <div className="kpi-card">
              <div className="kpi-label">Half-Open Probes</div>
              <div className="kpi-value">
                {data.circuit_breaker_config.half_open_max_probes}
              </div>
              <div className="kpi-sub tabular">
                Lease: {formatLatency(data.circuit_breaker_config.probe_lease_ms)}
              </div>
            </div>
          </div>

          {data.routes.map((route) => (
            <div key={route.id} className="card" style={{ display: "flex", flexDirection: "column", gap: 16 }}>
              <div className="card-header" style={{ marginBottom: 0 }}>
                <div>
                  <h2 className="card-title">
                    Route <code className="mono">{route.id}</code> (pattern:{" "}
                    <code className="mono">{route.pattern}</code>)
                  </h2>
                  <div className="card-meta" style={{ marginTop: 2 }}>
                    Fallback execution proceeds left to right on timeouts, network errors, 429, or 5xx.
                  </div>
                </div>
                <span className="badge badge-info" style={{ gap: 5 }}>
                  <ShieldCheck size={12} /> Keys Sanitized
                </span>
              </div>

              <div className="pipeline">
                {route.targets.map((target, idx) => {
                  const st = target.circuit_breaker.state;
                  const tone =
                    st === "open" ? "err" : st === "half-open" ? "warn" : "ok";
                  return (
                    <div key={target.name} style={{ display: "flex", alignItems: "center", gap: 8, flex: 1, minWidth: 200 }}>
                      <div className={`pipeline-node ${tone}`}>
                        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
                          <span className="mono" style={{ fontWeight: 600, fontSize: 13 }}>
                            {target.priority}. {target.name}
                          </span>
                          <CircuitStateBadge
                            state={target.circuit_breaker.state}
                            unavailable={target.circuit_breaker.unavailable}
                          />
                        </div>
                        <div className="mono" style={{ fontSize: 11.5, color: "var(--text-secondary)" }}>
                          {target.model || target.type}
                        </div>
                        <div className="tabular" style={{ fontSize: 11, color: "var(--text-muted)" }}>
                          failures: {target.circuit_breaker.failure_count ?? 0}/
                          {target.circuit_breaker.failure_threshold ??
                            data.circuit_breaker_config.failure_threshold}
                        </div>
                      </div>
                      {idx < route.targets.length - 1 && (
                        <ArrowRight size={15} className="pipeline-arrow" />
                      )}
                    </div>
                  );
                })}
              </div>

              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Priority</th>
                      <th>Provider</th>
                      <th>Type</th>
                      <th>Model</th>
                      <th>Sanitized Base URL</th>
                      <th>Credential</th>
                      <th>Breaker State</th>
                    </tr>
                  </thead>
                  <tbody>
                    {route.targets.map((t) => (
                      <tr key={t.name}>
                        <td className="tabular">{t.priority}</td>
                        <td className="mono" style={{ fontWeight: 550 }}>{t.name}</td>
                        <td className="mono" style={{ fontSize: 12, color: "var(--text-secondary)" }}>{t.type}</td>
                        <td className="mono" style={{ fontSize: 12 }}>{t.model || "—"}</td>
                        <td className="mono" style={{ fontSize: 12, color: "var(--text-muted)" }}>
                          {t.base_url || "—"}
                        </td>
                        <td>
                          {t.has_api_key ? (
                            <span className="badge badge-ok">configured</span>
                          ) : (
                            <span className="badge badge-neutral">none</span>
                          )}
                        </td>
                        <td>
                          <CircuitStateBadge
                            state={t.circuit_breaker.state}
                            unavailable={t.circuit_breaker.unavailable}
                          />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          ))}
        </>
      )}
    </>
  );
}
