"use client";

import { X } from "lucide-react";
import type { LogEntry } from "@/lib/types";
import { formatLatency, formatMicroUSD, formatNumber, formatTimestamp } from "@/lib/format";
import { PIIActionBadge, StatusCodeBadge } from "./StatusBadge";

export function LogDetailDrawer({
  entry,
  onClose,
}: {
  entry: LogEntry;
  onClose: () => void;
}) {
  return (
    <div
      className="backdrop backdrop-drawer"
      role="dialog"
      aria-modal="true"
      aria-labelledby="log-drawer-title"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="drawer">
        <div className="modal-header">
          <div>
            <h2 id="log-drawer-title" className="card-title">
              Request Trace Metadata
            </h2>
            <div className="mono" style={{ fontSize: 11.5, color: "var(--text-muted)", marginTop: 2 }}>
              {entry.request_id}
            </div>
          </div>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={onClose}
            aria-label="Close detail drawer"
          >
            <X size={16} />
          </button>
        </div>

        <div className="modal-body" style={{ flex: 1 }}>
          <div className="banner banner-info" style={{ fontSize: 12 }}>
            Privacy-safe telemetry record: raw prompts, completions, API keys,
            and PII values are never stored or displayed.
          </div>

          <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
            <StatusCodeBadge code={entry.status_code} />
            <span className="badge badge-neutral">{entry.outcome}</span>
            {entry.stream && <span className="badge badge-info">SSE stream</span>}
            {entry.fallback_used && (
              <span className="badge badge-warn">
                fallback x{entry.fallback_count}
              </span>
            )}
            <PIIActionBadge
              action={entry.pii_action}
              count={entry.pii_entities_count}
            />
          </div>

          <div className="card" style={{ padding: 14 }}>
            <div className="kv-grid">
              <span className="kv-key">Event ID</span>
              <span className="kv-val mono">{entry.event_id}</span>

              <span className="kv-key">Timestamp</span>
              <span className="kv-val tabular">{formatTimestamp(entry.timestamp)}</span>

              <span className="kv-key">Tenant</span>
              <span className="kv-val mono">{entry.tenant_id}</span>

              <span className="kv-key">API Key ID</span>
              <span className="kv-val mono">{entry.api_key_id}</span>

              <span className="kv-key">Key Prefix</span>
              <span className="kv-val mono">{entry.api_key_prefix || "—"}</span>

              <span className="kv-key">Provider</span>
              <span className="kv-val mono">{entry.provider}</span>

              <span className="kv-key">Model</span>
              <span className="kv-val mono">{entry.model}</span>
            </div>
          </div>

          <div className="card" style={{ padding: 14 }}>
            <div className="card-title" style={{ marginBottom: 10 }}>
              Performance & Cost
            </div>
            <div className="kv-grid">
              <span className="kv-key">Latency</span>
              <span className="kv-val tabular">{formatLatency(entry.latency_ms)}</span>

              <span className="kv-key">TTFT</span>
              <span className="kv-val tabular">{formatLatency(entry.ttft_ms)}</span>

              <span className="kv-key">Tokens (In / Out)</span>
              <span className="kv-val tabular">
                {formatNumber(entry.prompt_tokens)} / {formatNumber(entry.completion_tokens)} (
                {formatNumber(entry.total_tokens)} total)
              </span>

              <span className="kv-key">Usage Source</span>
              <span className="kv-val mono">{entry.usage_source || "—"}</span>

              <span className="kv-key">Cost</span>
              <span className="kv-val tabular mono">{formatMicroUSD(entry.cost_micro_usd)}</span>

              <span className="kv-key">Skipped Open</span>
              <span className="kv-val tabular">{entry.skipped_open_count}</span>
            </div>
          </div>

          {(entry.error_type || entry.error_code || (entry.pii_types && entry.pii_types.length > 0)) && (
            <div className="card" style={{ padding: 14 }}>
              <div className="card-title" style={{ marginBottom: 10 }}>
                Guardrail & Error Metadata
              </div>
              <div className="kv-grid">
                {entry.error_type && (
                  <>
                    <span className="kv-key">Error Type</span>
                    <span className="kv-val mono">{entry.error_type}</span>
                  </>
                )}
                {entry.error_code && (
                  <>
                    <span className="kv-key">Error Code</span>
                    <span className="kv-val mono">{entry.error_code}</span>
                  </>
                )}
                {entry.pii_types && entry.pii_types.length > 0 && (
                  <>
                    <span className="kv-key">Detected PII Types</span>
                    <span className="kv-val" style={{ display: "flex", gap: 6, flexWrap: "wrap" }}>
                      {entry.pii_types.map((t) => (
                        <span key={t} className="badge badge-warn mono">
                          {t}
                        </span>
                      ))}
                    </span>
                  </>
                )}
              </div>
            </div>
          )}
        </div>

        <div className="modal-footer">
          <button type="button" className="btn" onClick={onClose}>
            Close
          </button>
        </div>
      </div>
    </div>
  );
}
