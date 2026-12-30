"use client";

import { X } from "lucide-react";
import { useEffect } from "react";
import {
  formatCostUSD,
  formatDurationMs,
  formatInteger,
  formatTimestamp,
} from "@/lib/format";
import { sanitizeLogEntry } from "@/lib/sanitize";
import type { LogEntry } from "@/lib/types";
import { StatusBadge, httpStatusTone, piiActionTone } from "./StatusBadge";
import styles from "./LogDetailDrawer.module.css";

export function LogDetailDrawer({
  entry,
  onClose,
}: {
  entry: LogEntry | null;
  onClose: () => void;
}) {
  useEffect(() => {
    if (!entry) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [entry, onClose]);

  if (!entry) return null;

  // Enforce allowlist before rendering so unexpected payload fields can never appear (DLOG-03 / N3).
  const safe = sanitizeLogEntry(entry);

  return (
    <div
      className="drawerBackdrop"
      role="dialog"
      aria-modal="true"
      aria-label="Request log details"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="drawerPanel">
        <div className="modalHeader">
          <div>
            <h2 className="modalTitle">Request Telemetry</h2>
            <p className="mono" style={{ margin: "0.2rem 0 0", fontSize: "0.75rem", color: "var(--text-muted)" }}>
              {safe.request_id || safe.event_id}
            </p>
          </div>
          <button
            type="button"
            className="btn btnGhost btnSm"
            onClick={onClose}
            aria-label="Close log details"
          >
            <X size={16} aria-hidden="true" />
          </button>
        </div>

        <div className={styles.body}>
          <p className={styles.notice}>
            Privacy-safe telemetry metadata only. Prompts, completions, API keys, and raw PII are
            never stored or displayed.
          </p>

          <div>
            <h3 className={styles.sectionTitle}>Request & Routing</h3>
            <dl className={styles.grid}>
              <dt className={styles.key}>Event ID</dt>
              <dd className={`mono ${styles.val}`}>{safe.event_id || "—"}</dd>
              <dt className={styles.key}>Request ID</dt>
              <dd className={`mono ${styles.val}`}>{safe.request_id || "—"}</dd>
              <dt className={styles.key}>Timestamp</dt>
              <dd className={`mono ${styles.val}`}>{formatTimestamp(safe.timestamp)}</dd>
              <dt className={styles.key}>Tenant ID</dt>
              <dd className={`mono ${styles.val}`}>{safe.tenant_id || "—"}</dd>
              <dt className={styles.key}>API Key ID</dt>
              <dd className={`mono ${styles.val}`}>{safe.api_key_id || "—"}</dd>
              <dt className={styles.key}>Key Prefix</dt>
              <dd className={`mono ${styles.val}`}>{safe.api_key_prefix ?? "—"}</dd>
              <dt className={styles.key}>Provider</dt>
              <dd className={`mono ${styles.val}`}>{safe.provider || "—"}</dd>
              <dt className={styles.key}>Model</dt>
              <dd className={`mono ${styles.val}`}>{safe.model || "—"}</dd>
              <dt className={styles.key}>Stream</dt>
              <dd className={styles.val}>{safe.stream ? "SSE stream" : "JSON"}</dd>
            </dl>
          </div>

          <div>
            <h3 className={styles.sectionTitle}>Outcome & Errors</h3>
            <dl className={styles.grid}>
              <dt className={styles.key}>HTTP Status</dt>
              <dd className={styles.val}>
                <StatusBadge tone={httpStatusTone(safe.status_code)} mono>
                  {safe.status_code}
                </StatusBadge>
              </dd>
              <dt className={styles.key}>Outcome</dt>
              <dd className={`mono ${styles.val}`}>{safe.outcome || "—"}</dd>
              <dt className={styles.key}>Error Type</dt>
              <dd className={`mono ${styles.val}`}>{safe.error_type ?? "—"}</dd>
              <dt className={styles.key}>Error Code</dt>
              <dd className={`mono ${styles.val}`}>{safe.error_code ?? "—"}</dd>
              <dt className={styles.key}>Fallback Used</dt>
              <dd className={styles.val}>{safe.fallback_used ? "Yes" : "No"}</dd>
              <dt className={styles.key}>Fallback Count</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.fallback_count)}</dd>
              <dt className={styles.key}>Skipped Open</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.skipped_open_count)}</dd>
            </dl>
          </div>

          <div>
            <h3 className={styles.sectionTitle}>Usage, Cost & Latency</h3>
            <dl className={styles.grid}>
              <dt className={styles.key}>Prompt Tokens</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.prompt_tokens)}</dd>
              <dt className={styles.key}>Completion Tokens</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.completion_tokens)}</dd>
              <dt className={styles.key}>Total Tokens</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.total_tokens)}</dd>
              <dt className={styles.key}>Usage Source</dt>
              <dd className={`mono ${styles.val}`}>{safe.usage_source ?? "—"}</dd>
              <dt className={styles.key}>Cost (USD)</dt>
              <dd className={`mono ${styles.val}`}>{formatCostUSD(safe.cost_usd)}</dd>
              <dt className={styles.key}>Cost (micro-USD)</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.cost_micro_usd)}</dd>
              <dt className={styles.key}>Latency</dt>
              <dd className={`mono ${styles.val}`}>{formatDurationMs(safe.latency_ms)}</dd>
              <dt className={styles.key}>TTFT</dt>
              <dd className={`mono ${styles.val}`}>{formatDurationMs(safe.ttft_ms)}</dd>
            </dl>
          </div>

          <div>
            <h3 className={styles.sectionTitle}>PII Guardrail</h3>
            <dl className={styles.grid}>
              <dt className={styles.key}>Action</dt>
              <dd className={styles.val}>
                <StatusBadge tone={piiActionTone(safe.pii_action)}>
                  {safe.pii_action ?? "none"}
                </StatusBadge>
              </dd>
              <dt className={styles.key}>Entities Count</dt>
              <dd className={`mono ${styles.val}`}>{formatInteger(safe.pii_entities_count)}</dd>
              <dt className={styles.key}>Detected Types</dt>
              <dd className={`mono ${styles.val}`}>
                {safe.pii_types && safe.pii_types.length > 0 ? safe.pii_types.join(", ") : "—"}
              </dd>
            </dl>
          </div>
        </div>
      </div>
    </div>
  );
}
