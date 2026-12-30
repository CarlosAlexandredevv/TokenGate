"use client";

import { Filter, RefreshCw, SearchX } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { ApiError, apiFetch } from "@/lib/api-client";
import {
  formatCostUSD,
  formatDurationMs,
  formatInteger,
  formatTimestamp,
} from "@/lib/format";
import {
  DEFAULT_LOGS_FILTERS,
  PAGE_SIZE_OPTIONS,
  buildLogsQuery,
  type LogsFilterState,
} from "@/lib/logs";
import type { LogEntry, LogsPage } from "@/lib/types";
import { LogDetailDrawer } from "./LogDetailDrawer";
import { EmptyState, ErrorBanner, LoadingSkeleton } from "./StateBlocks";
import { StatusBadge, httpStatusTone, piiActionTone } from "./StatusBadge";
import styles from "./LogsClient.module.css";

export function LogsClient() {
  const [draft, setDraft] = useState<LogsFilterState>(DEFAULT_LOGS_FILTERS);
  const [applied, setApplied] = useState<LogsFilterState>(DEFAULT_LOGS_FILTERS);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [page, setPage] = useState<LogsPage | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<{ message: string; requestId?: string } | null>(null);
  const [selected, setSelected] = useState<LogEntry | null>(null);
  const requestSeqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  const fetchLogs = useCallback(async (filters: LogsFilterState) => {
    const built = buildLogsQuery(filters);
    if (!built.ok) {
      setFieldErrors(built.fieldErrors);
      return;
    }
    setFieldErrors({});
    const seq = ++requestSeqRef.current;
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;

    setLoading(true);
    setError(null);
    try {
      const { data } = await apiFetch<LogsPage>(`/api/admin/logs?${built.queryString}`, {
        signal: controller.signal,
      });
      if (seq !== requestSeqRef.current) return;
      setPage(data);
    } catch (err) {
      if (seq !== requestSeqRef.current) return;
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (err instanceof ApiError) {
        if (err.status === 401) return;
        setError({ message: err.message, requestId: err.requestId });
      } else {
        setError({ message: "Network error while loading telemetry logs." });
      }
    } finally {
      if (seq === requestSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    void fetchLogs(applied);
    return () => {
      abortRef.current?.abort();
    };
  }, [applied, fetchLogs]);

  function handleApplyFilters(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const next: LogsFilterState = { ...draft, offset: 0 };
    const built = buildLogsQuery(next);
    if (!built.ok) {
      setFieldErrors(built.fieldErrors);
      return;
    }
    setFieldErrors({});
    setDraft(next);
    setApplied(next);
  }

  function handleClearFilters() {
    const reset: LogsFilterState = { ...DEFAULT_LOGS_FILTERS, limit: applied.limit };
    setFieldErrors({});
    setDraft(reset);
    setApplied(reset);
  }

  function handlePageSizeChange(limit: number) {
    const next: LogsFilterState = { ...applied, limit, offset: 0 };
    setDraft((prev) => ({ ...prev, limit, offset: 0 }));
    setApplied(next);
  }

  function handlePrevPage() {
    const nextOffset = Math.max(0, applied.offset - applied.limit);
    setApplied((prev) => ({ ...prev, offset: nextOffset }));
    setDraft((prev) => ({ ...prev, offset: nextOffset }));
  }

  function handleNextPage() {
    const nextOffset = applied.offset + applied.limit;
    setApplied((prev) => ({ ...prev, offset: nextOffset }));
    setDraft((prev) => ({ ...prev, offset: nextOffset }));
  }

  const rows = page?.data ?? [];
  const total = page?.pagination.total ?? 0;
  const startIdx = total === 0 ? 0 : (page?.pagination.offset ?? 0) + 1;
  const endIdx = Math.min(total, (page?.pagination.offset ?? 0) + rows.length);
  const canPrev = applied.offset > 0;
  const canNext = Boolean(page?.pagination.has_more);

  return (
    <section>
      <div className="pageHeader">
        <div>
          <h1 className="pageTitle">Logs</h1>
          <p className="pageSubtitle">
            Search and inspect privacy-safe request telemetry without prompts or raw PII.
          </p>
        </div>
        <div className="toolbar">
          <button
            type="button"
            className="btn btnSm"
            onClick={() => void fetchLogs(applied)}
            disabled={loading}
          >
            <RefreshCw size={14} aria-hidden="true" />
            Refresh
          </button>
        </div>
      </div>

      <div className="card" style={{ marginBottom: "1.15rem" }}>
        <form className="cardBody" onSubmit={handleApplyFilters} noValidate>
          <div className={styles.filterGrid}>
            <div>
              <label htmlFor="filter-request-id" className="fieldLabel">
                Request ID
              </label>
              <input
                id="filter-request-id"
                className="input mono"
                placeholder="req-..."
                value={draft.request_id}
                onChange={(e) => setDraft({ ...draft, request_id: e.target.value })}
              />
              {fieldErrors.request_id ? <p className="fieldError">{fieldErrors.request_id}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-api-key-id" className="fieldLabel">
                API Key ID
              </label>
              <input
                id="filter-api-key-id"
                className="input mono"
                placeholder="Key ID"
                value={draft.api_key_id}
                onChange={(e) => setDraft({ ...draft, api_key_id: e.target.value })}
              />
              {fieldErrors.api_key_id ? <p className="fieldError">{fieldErrors.api_key_id}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-provider" className="fieldLabel">
                Provider
              </label>
              <input
                id="filter-provider"
                className="input mono"
                placeholder="openai, mock..."
                value={draft.provider}
                onChange={(e) => setDraft({ ...draft, provider: e.target.value })}
              />
              {fieldErrors.provider ? <p className="fieldError">{fieldErrors.provider}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-model" className="fieldLabel">
                Model
              </label>
              <input
                id="filter-model"
                className="input mono"
                placeholder="gpt-4o-mini..."
                value={draft.model}
                onChange={(e) => setDraft({ ...draft, model: e.target.value })}
              />
              {fieldErrors.model ? <p className="fieldError">{fieldErrors.model}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-status" className="fieldLabel">
                Status
              </label>
              <input
                id="filter-status"
                className="input mono"
                placeholder="2xx, 4xx, 5xx, 429..."
                value={draft.status}
                onChange={(e) => setDraft({ ...draft, status: e.target.value })}
              />
              {fieldErrors.status ? <p className="fieldError">{fieldErrors.status}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-pii-action" className="fieldLabel">
                PII Action
              </label>
              <select
                id="filter-pii-action"
                className="select"
                value={draft.pii_action}
                onChange={(e) => setDraft({ ...draft, pii_action: e.target.value })}
              >
                <option value="">All actions</option>
                <option value="none">none</option>
                <option value="off">off</option>
                <option value="redacted">redacted</option>
                <option value="blocked">blocked</option>
              </select>
              {fieldErrors.pii_action ? <p className="fieldError">{fieldErrors.pii_action}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-from" className="fieldLabel">
                From (RFC3339)
              </label>
              <input
                id="filter-from"
                className="input mono"
                placeholder="2026-12-29T00:00:00Z"
                value={draft.from}
                onChange={(e) => setDraft({ ...draft, from: e.target.value })}
              />
              {fieldErrors.from ? <p className="fieldError">{fieldErrors.from}</p> : null}
            </div>

            <div>
              <label htmlFor="filter-to" className="fieldLabel">
                To (RFC3339)
              </label>
              <input
                id="filter-to"
                className="input mono"
                placeholder="2026-12-30T23:59:59Z"
                value={draft.to}
                onChange={(e) => setDraft({ ...draft, to: e.target.value })}
              />
              {fieldErrors.to ? <p className="fieldError">{fieldErrors.to}</p> : null}
            </div>
          </div>

          <div className={styles.filterActions}>
            <div style={{ display: "flex", alignItems: "center", gap: "0.5rem" }}>
              <label htmlFor="logs-page-size" className="fieldLabel" style={{ marginBottom: 0 }}>
                Page size
              </label>
              <select
                id="logs-page-size"
                className="select"
                style={{ width: "auto", minWidth: 82 }}
                value={applied.limit}
                onChange={(e) => handlePageSizeChange(Number(e.target.value))}
              >
                {PAGE_SIZE_OPTIONS.map((size) => (
                  <option key={size} value={size}>
                    {size}
                  </option>
                ))}
              </select>
            </div>
            <div style={{ display: "flex", gap: "0.5rem" }}>
              <button type="button" className="btn btnSm" onClick={handleClearFilters}>
                Clear filters
              </button>
              <button type="submit" className="btn btnPrimary btnSm">
                <Filter size={14} aria-hidden="true" />
                Apply filters
              </button>
            </div>
          </div>
        </form>
      </div>

      {error ? (
        <div style={{ marginBottom: "1.15rem" }}>
          <ErrorBanner
            title="Failed to load telemetry logs"
            message={error.message}
            requestId={error.requestId}
            onRetry={() => void fetchLogs(applied)}
          />
        </div>
      ) : null}

      <div className="card">
        {loading && !page ? (
          <div className="cardBody">
            <LoadingSkeleton rows={6} />
          </div>
        ) : rows.length === 0 ? (
          <EmptyState
            icon={<SearchX size={20} />}
            title="No logs match your filters"
            description="Try broadening the time window or clearing active filters."
            action={
              <button type="button" className="btn btnSm" onClick={handleClearFilters}>
                Clear filters
              </button>
            }
          />
        ) : (
          <>
            <div className="tableScroll">
              <table className="dataTable">
                <thead>
                  <tr>
                    <th>Timestamp</th>
                    <th>Request ID</th>
                    <th>Provider / Model</th>
                    <th>Status</th>
                    <th>Outcome</th>
                    <th>Latency / TTFT</th>
                    <th>Tokens</th>
                    <th>Cost</th>
                    <th>Fallbacks</th>
                    <th>PII Action</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((entry) => (
                    <tr
                      key={entry.event_id || entry.request_id}
                      className="clickable"
                      tabIndex={0}
                      onClick={() => setSelected(entry)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          setSelected(entry);
                        }
                      }}
                    >
                      <td className="mono">{formatTimestamp(entry.timestamp)}</td>
                      <td className="mono">{entry.request_id}</td>
                      <td>
                        <div className="mono">{entry.provider}</div>
                        <div className="mono" style={{ fontSize: "0.75rem", color: "var(--text-muted)" }}>
                          {entry.model}
                        </div>
                      </td>
                      <td>
                        <StatusBadge tone={httpStatusTone(entry.status_code)} mono>
                          {entry.status_code}
                        </StatusBadge>
                      </td>
                      <td className="mono">{entry.outcome}</td>
                      <td className="mono">
                        {formatDurationMs(entry.latency_ms)}
                        {entry.ttft_ms !== undefined ? (
                          <span style={{ color: "var(--text-muted)" }}>
                            {" "}
                            / {formatDurationMs(entry.ttft_ms)}
                          </span>
                        ) : null}
                      </td>
                      <td className="mono">{formatInteger(entry.total_tokens)}</td>
                      <td className="mono">{formatCostUSD(entry.cost_usd)}</td>
                      <td className="mono">{formatInteger(entry.fallback_count)}</td>
                      <td>
                        <StatusBadge tone={piiActionTone(entry.pii_action)}>
                          {entry.pii_action ?? "none"}
                        </StatusBadge>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className={styles.paginationBar}>
              <span className="mono">
                Showing {formatInteger(startIdx)}–{formatInteger(endIdx)} of{" "}
                {formatInteger(total)}
              </span>
              <div className={styles.paginationControls}>
                <button
                  type="button"
                  className="btn btnSm"
                  disabled={!canPrev || loading}
                  onClick={handlePrevPage}
                >
                  Previous
                </button>
                <button
                  type="button"
                  className="btn btnSm"
                  disabled={!canNext || loading}
                  onClick={handleNextPage}
                >
                  Next
                </button>
              </div>
            </div>
          </>
        )}
      </div>

      <LogDetailDrawer entry={selected} onClose={() => setSelected(null)} />
    </section>
  );
}
