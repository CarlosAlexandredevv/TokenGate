"use client";

import { useCallback, useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, RefreshCw, ScrollText, Search } from "lucide-react";
import { fetchLogs, GatewayApiError } from "@/lib/api";
import { getDemoLogs } from "@/lib/demo-data";
import { formatLatency, formatMicroUSD, formatNumber, formatTimestamp } from "@/lib/format";
import { useSession } from "@/lib/session";
import type { LogEntry, LogsFilters, LogsPage } from "@/lib/types";
import { LogDetailDrawer } from "@/components/LogDetailDrawer";
import { PIIActionBadge, StatusCodeBadge } from "@/components/StatusBadge";

const PAGE_SIZE = 25;

export default function LogsPage() {
  const { gatewayUrl, adminApiKey, demoMode, hydrated, setSettingsOpen, setDemoMode } =
    useSession();

  const [requestId, setRequestId] = useState("");
  const [provider, setProvider] = useState("");
  const [model, setModel] = useState("");
  const [status, setStatus] = useState("");
  const [piiAction, setPiiAction] = useState("");
  const [apiKeyId, setApiKeyId] = useState("");
  const [offset, setOffset] = useState(0);

  const [pageData, setPageData] = useState<LogsPage | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<{ status: number; message: string } | null>(null);
  const [selected, setSelected] = useState<LogEntry | null>(null);

  const load = useCallback(
    async (overrideOffset?: number) => {
      if (!hydrated) return;
      const effOffset = overrideOffset ?? offset;

      if (demoMode) {
        const base = getDemoLogs();
        const filtered = base.data.filter((row) => {
          if (requestId && !row.request_id.includes(requestId.trim())) return false;
          if (provider && row.provider !== provider.trim()) return false;
          if (model && !row.model.includes(model.trim())) return false;
          if (status) {
            if (status.endsWith("xx")) {
              if (!String(row.status_code).startsWith(status[0])) return false;
            } else if (String(row.status_code) !== status) {
              return false;
            }
          }
          if (piiAction && (row.pii_action || "none") !== piiAction) return false;
          if (apiKeyId && !row.api_key_id.includes(apiKeyId.trim())) return false;
          return true;
        });
        setError(null);
        setPageData({
          data: filtered,
          pagination: {
            limit: PAGE_SIZE,
            offset: 0,
            total: filtered.length,
            has_more: false,
          },
        });
        return;
      }

      if (!adminApiKey) {
        setPageData(null);
        setError(null);
        return;
      }

      const filters: LogsFilters = {
        limit: PAGE_SIZE,
        offset: effOffset,
        request_id: requestId,
        provider,
        model,
        status,
        pii_action: piiAction,
        api_key_id: apiKeyId,
      };

      setLoading(true);
      setError(null);
      try {
        const res = await fetchLogs(gatewayUrl, adminApiKey, filters);
        setPageData(res);
      } catch (err) {
        setPageData(null);
        if (err instanceof GatewayApiError) {
          setError({ status: err.status, message: err.message });
        } else {
          setError({ status: 0, message: "Failed to load telemetry logs." });
        }
      } finally {
        setLoading(false);
      }
    },
    [
      hydrated,
      demoMode,
      gatewayUrl,
      adminApiKey,
      offset,
      requestId,
      provider,
      model,
      status,
      piiAction,
      apiKeyId,
    ],
  );

  useEffect(() => {
    void load();
  }, [load]);

  const handleApply = (e: React.FormEvent) => {
    e.preventDefault();
    setOffset(0);
    void load(0);
  };

  const handleReset = () => {
    setRequestId("");
    setProvider("");
    setModel("");
    setStatus("");
    setPiiAction("");
    setApiKeyId("");
    setOffset(0);
  };

  return (
    <>
      <div className="page-header">
        <div>
          <h1 className="page-title">Trace Logs</h1>
          <p className="page-subtitle">
            Privacy-safe telemetry events from PostgreSQL. No raw prompts or PII stored.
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
          <ScrollText size={28} color="var(--accent)" />
          <div style={{ fontSize: 15, fontWeight: 600, color: "var(--text-primary)" }}>
            Admin authentication required
          </div>
          <p style={{ margin: 0, maxWidth: 440, fontSize: 13 }}>
            Connect with your <code className="mono">ADMIN_API_KEY</code> to search{" "}
            <code className="mono">/admin/logs</code> or toggle Demo Preview.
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

      {(demoMode || adminApiKey) && (
        <form className="card" onSubmit={handleApply}>
          <div className="filter-bar">
            <div className="field">
              <label className="field-label" htmlFor="f-req">
                Request ID
              </label>
              <input
                id="f-req"
                className="input mono"
                value={requestId}
                onChange={(e) => setRequestId(e.target.value)}
                placeholder="req_..."
              />
            </div>

            <div className="field">
              <label className="field-label" htmlFor="f-prov">
                Provider
              </label>
              <input
                id="f-prov"
                className="input mono"
                value={provider}
                onChange={(e) => setProvider(e.target.value)}
                placeholder="openai"
              />
            </div>

            <div className="field">
              <label className="field-label" htmlFor="f-model">
                Model
              </label>
              <input
                id="f-model"
                className="input mono"
                value={model}
                onChange={(e) => setModel(e.target.value)}
                placeholder="gpt-4o-mini"
              />
            </div>

            <div className="field">
              <label className="field-label" htmlFor="f-status">
                Status
              </label>
              <select
                id="f-status"
                className="select"
                value={status}
                onChange={(e) => setStatus(e.target.value)}
              >
                <option value="">All</option>
                <option value="2xx">2xx</option>
                <option value="4xx">4xx</option>
                <option value="5xx">5xx</option>
                <option value="402">402 Budget</option>
                <option value="422">422 PII</option>
                <option value="429">429 Rate Limit</option>
              </select>
            </div>

            <div className="field">
              <label className="field-label" htmlFor="f-pii">
                PII Action
              </label>
              <select
                id="f-pii"
                className="select"
                value={piiAction}
                onChange={(e) => setPiiAction(e.target.value)}
              >
                <option value="">All</option>
                <option value="none">none</option>
                <option value="redacted">redacted</option>
                <option value="blocked">blocked</option>
                <option value="off">off</option>
              </select>
            </div>

            <div style={{ display: "flex", gap: 6 }}>
              <button type="submit" className="btn btn-primary" style={{ flex: 1 }}>
                <Search size={14} />
                <span>Filter</span>
              </button>
              <button type="button" className="btn" onClick={handleReset}>
                Clear
              </button>
            </div>
          </div>
        </form>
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

      {pageData && (
        <div className="card" style={{ padding: 0, overflow: "hidden" }}>
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Timestamp</th>
                  <th>Request ID</th>
                  <th>Provider / Model</th>
                  <th>Status</th>
                  <th>PII</th>
                  <th>Latency</th>
                  <th>Tokens</th>
                  <th>Cost</th>
                </tr>
              </thead>
              <tbody>
                {pageData.data.length === 0 ? (
                  <tr>
                    <td colSpan={8} style={{ textAlign: "center", padding: 36, color: "var(--text-muted)" }}>
                      No matching telemetry records found.
                    </td>
                  </tr>
                ) : (
                  pageData.data.map((row) => (
                    <tr
                      key={row.event_id}
                      className="clickable"
                      onClick={() => setSelected(row)}
                    >
                      <td className="tabular" style={{ whiteSpace: "nowrap", color: "var(--text-secondary)", fontSize: 12 }}>
                        {formatTimestamp(row.timestamp)}
                      </td>
                      <td className="mono" style={{ fontSize: 12 }}>
                        {row.request_id}
                        {row.fallback_used && (
                          <span className="badge badge-warn" style={{ marginLeft: 6, fontSize: 10 }}>
                            fb:{row.fallback_count}
                          </span>
                        )}
                      </td>
                      <td>
                        <div className="mono" style={{ fontSize: 12.5 }}>{row.provider}</div>
                        <div className="mono" style={{ fontSize: 11, color: "var(--text-muted)" }}>
                          {row.model}
                        </div>
                      </td>
                      <td>
                        <StatusCodeBadge code={row.status_code} />
                      </td>
                      <td>
                        <PIIActionBadge action={row.pii_action} count={row.pii_entities_count} />
                      </td>
                      <td className="tabular" style={{ fontSize: 12.5 }}>
                        {formatLatency(row.latency_ms)}
                        {row.ttft_ms !== undefined && (
                          <div style={{ fontSize: 11, color: "var(--text-muted)" }}>
                            TTFT {formatLatency(row.ttft_ms)}
                          </div>
                        )}
                      </td>
                      <td className="tabular" style={{ fontSize: 12.5 }}>
                        {formatNumber(row.total_tokens)}
                      </td>
                      <td className="mono tabular" style={{ fontSize: 12 }}>
                        {formatMicroUSD(row.cost_micro_usd)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>

          <div className="pagination" style={{ padding: "12px 16px", borderTop: "1px solid var(--border-subtle)" }}>
            <span className="tabular">
              Showing {pageData.data.length} of {formatNumber(pageData.pagination.total)} events
              (offset {pageData.pagination.offset})
            </span>
            <div style={{ display: "flex", gap: 6 }}>
              <button
                type="button"
                className="btn btn-sm"
                disabled={offset <= 0 || loading}
                onClick={() => setOffset((o) => Math.max(0, o - PAGE_SIZE))}
              >
                <ChevronLeft size={14} /> Prev
              </button>
              <button
                type="button"
                className="btn btn-sm"
                disabled={!pageData.pagination.has_more || loading}
                onClick={() => setOffset((o) => o + PAGE_SIZE)}
              >
                Next <ChevronRight size={14} />
              </button>
            </div>
          </div>
        </div>
      )}

      {selected && (
        <LogDetailDrawer entry={selected} onClose={() => setSelected(null)} />
      )}
    </>
  );
}
