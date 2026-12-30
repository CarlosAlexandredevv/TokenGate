"use client";

import { AlertTriangle, ArrowRight, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, apiFetch } from "@/lib/api-client";
import { formatDurationMs, formatInteger, formatTimestamp } from "@/lib/format";
import { sanitizeRoutesResponse } from "@/lib/sanitize";
import type { AdminRoutesResponse } from "@/lib/types";
import { AutoRefreshToggle } from "./AutoRefreshToggle";
import { EmptyState, ErrorBanner, LoadingSkeleton } from "./StateBlocks";
import { StatusBadge, breakerStateTone } from "./StatusBadge";
import styles from "./RoutesClient.module.css";

function failureColor(state: string, failures: number, threshold: number): string {
  if (state === "open") return "var(--danger)";
  if (state === "half-open") return "var(--warning)";
  if (threshold > 0 && failures >= threshold / 2) return "var(--warning)";
  return "var(--accent)";
}

export function RoutesClient({
  extraControls,
  externalRefreshToken = 0,
}: {
  extraControls?: React.ReactNode;
  externalRefreshToken?: number;
}) {
  const [autoRefresh, setAutoRefresh] = useState(false);
  const [data, setData] = useState<AdminRoutesResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<{ message: string; requestId?: string } | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  const loadRoutes = useCallback(async () => {
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;

    setLoading(true);
    setError(null);
    try {
      const { data: raw } = await apiFetch<AdminRoutesResponse>("/api/admin/routes", {
        signal: controller.signal,
      });
      // Enforce allowlist defensively so secret fields can never render (DRTE-02 / N3).
      setData(sanitizeRoutesResponse(raw));
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (err instanceof ApiError) {
        if (err.status === 401) return;
        setError({ message: err.message, requestId: err.requestId });
      } else {
        setError({ message: "Network error while loading routes." });
      }
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadRoutes();
    return () => {
      abortRef.current?.abort();
    };
  }, [externalRefreshToken, loadRoutes]);

  const routes = data?.routes ?? [];
  const hasAnyTargets = routes.some((r) => r.targets.length > 0);
  const policy = data?.circuit_breaker_config;

  return (
    <section>
      <div className="pageHeader">
        <div>
          <h1 className="pageTitle">Routes &amp; Circuit Breakers</h1>
          <p className="pageSubtitle">
            Ordered fallback chains, sanitized provider targets, and live Redis breaker states.
          </p>
        </div>
        <div className="toolbar">
          <AutoRefreshToggle
            enabled={autoRefresh}
            onToggle={setAutoRefresh}
            onTick={() => void loadRoutes()}
          />
          {extraControls}
          <button
            type="button"
            className="btn btnSm"
            onClick={() => void loadRoutes()}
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
            title="Failed to load routes"
            message={error.message}
            requestId={error.requestId}
            onRetry={() => void loadRoutes()}
          />
        </div>
      ) : null}

      {loading && !data ? (
        <div className="card">
          <div className="cardBody">
            <LoadingSkeleton rows={5} />
          </div>
        </div>
      ) : data && policy ? (
        <>
          <div className={styles.policyGrid}>
            <div className={styles.policyCard}>
              <span className={styles.policyLabel}>Attempt Timeout</span>
              <span className={`mono ${styles.policyValue}`}>
                {formatDurationMs(data.attempt_timeout_ms)}
              </span>
            </div>
            <div className={styles.policyCard}>
              <span className={styles.policyLabel}>Failure Threshold</span>
              <span className={`mono ${styles.policyValue}`}>
                {formatInteger(policy.failure_threshold)}
              </span>
            </div>
            <div className={styles.policyCard}>
              <span className={styles.policyLabel}>Cooldown</span>
              <span className={`mono ${styles.policyValue}`}>
                {formatDurationMs(policy.cooldown_ms)}
              </span>
            </div>
            <div className={styles.policyCard}>
              <span className={styles.policyLabel}>Half-Open Probes</span>
              <span className={`mono ${styles.policyValue}`}>
                {formatInteger(policy.half_open_max_probes)}
              </span>
            </div>
            <div className={styles.policyCard}>
              <span className={styles.policyLabel}>Probe Lease</span>
              <span className={`mono ${styles.policyValue}`}>
                {formatDurationMs(policy.probe_lease_ms)}
              </span>
            </div>
          </div>

          {routes.length === 0 || !hasAnyTargets ? (
            <div className="card">
              <EmptyState
                title="No provider routes configured"
                description="Configure primary and fallback providers in the gateway environment to inspect them here."
              />
            </div>
          ) : (
            <div style={{ display: "flex", flexDirection: "column", gap: "1.15rem" }}>
              {routes.map((route) => {
                const orderedTargets = [...route.targets].sort((a, b) => a.priority - b.priority);
                return (
                  <div key={route.id} className="card">
                    <div className="cardHeader" style={{ flexWrap: "wrap" }}>
                      <div style={{ display: "flex", alignItems: "center", gap: "0.6rem" }}>
                        <h2 className="cardTitle">
                          Route <span className="mono">{route.id}</span>
                        </h2>
                        <StatusBadge tone="neutral" mono>
                          {route.pattern}
                        </StatusBadge>
                      </div>
                      <div className={styles.chainPillRow}>
                        {route.fallback_chain.map((name, idx) => (
                          <span key={`${name}-${idx}`} style={{ display: "inline-flex", alignItems: "center", gap: "0.35rem" }}>
                            {idx > 0 ? <ArrowRight size={12} aria-hidden="true" /> : null}
                            <span className="mono">{name}</span>
                          </span>
                        ))}
                      </div>
                    </div>

                    <div className="cardBody">
                      <div className={styles.chainList}>
                        {orderedTargets.map((target) => {
                          const cb = target.circuit_breaker;
                          const threshold = cb.failure_threshold || policy.failure_threshold || 1;
                          const pct = Math.max(0, Math.min(100, (cb.failures / threshold) * 100));

                          return (
                            <article key={`${route.id}-${target.name}-${target.priority}`} className={styles.targetCard}>
                              <div className={styles.targetMain}>
                                <div className={styles.targetHeader}>
                                  <span className={`mono ${styles.priorityBadge}`}>
                                    #{target.priority}
                                  </span>
                                  <h3 className={`mono ${styles.targetName}`}>{target.name}</h3>
                                  <StatusBadge tone="info" mono>
                                    {target.type}
                                  </StatusBadge>
                                  <StatusBadge tone={target.has_api_key ? "success" : "neutral"}>
                                    {target.has_api_key ? "API key configured" : "No API key"}
                                  </StatusBadge>
                                </div>
                                <div className={styles.metaLine}>
                                  <span>
                                    Model: <span className="mono">{target.model ?? "—"}</span>
                                  </span>
                                  <span>
                                    Base URL: <span className="mono">{target.base_url ?? "—"}</span>
                                  </span>
                                </div>
                              </div>

                              <div className={styles.breakerBox}>
                                <div className={styles.breakerTop}>
                                  <StatusBadge tone={breakerStateTone(cb.state)} dot>
                                    {cb.state}
                                  </StatusBadge>
                                  <span className="mono" style={{ fontSize: "0.78rem", color: "var(--text-secondary)" }}>
                                    Failures: {formatInteger(cb.failures)} /{" "}
                                    {formatInteger(cb.failure_threshold)}
                                  </span>
                                </div>

                                <div className={styles.failureTrack}>
                                  <div
                                    className={styles.failureFill}
                                    style={{
                                      width: `${pct}%`,
                                      background: failureColor(cb.state, cb.failures, threshold),
                                    }}
                                  />
                                </div>

                                <div className={styles.metaLine} style={{ fontSize: "0.75rem" }}>
                                  <span>Cooldown: {formatDurationMs(cb.cooldown_ms)}</span>
                                  {cb.open_until ? (
                                    <span>Open until: {formatTimestamp(cb.open_until)}</span>
                                  ) : null}
                                  {cb.probe_until ? (
                                    <span>Probe until: {formatTimestamp(cb.probe_until)}</span>
                                  ) : null}
                                </div>

                                {cb.unavailable ? (
                                  <span className={styles.unavailableNote} role="status">
                                    <AlertTriangle size={14} aria-hidden="true" />
                                    Breaker state unavailable
                                  </span>
                                ) : null}
                              </div>
                            </article>
                          );
                        })}
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </>
      ) : null}
    </section>
  );
}
