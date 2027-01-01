"use client";

import { useCallback, useEffect, useState } from "react";
import { Ban, KeyRound, Plus, RefreshCw } from "lucide-react";
import {
  createAPIKey,
  fetchAPIKeys,
  GatewayApiError,
  revokeAPIKey,
} from "@/lib/api";
import { DEMO_KEYS } from "@/lib/demo-data";
import { formatMicroUSD, formatNumber, formatTimestamp } from "@/lib/format";
import { useSession } from "@/lib/session";
import type { APIKeyRecord, CreateAPIKeyPayload } from "@/lib/types";
import { CreateKeyModal, RevealKeyModal } from "@/components/KeyModals";
import { KeyStatusBadge } from "@/components/StatusBadge";

export default function APIKeysPage() {
  const { gatewayUrl, adminApiKey, demoMode, hydrated, setSettingsOpen, setDemoMode } =
    useSession();
  const [keys, setKeys] = useState<APIKeyRecord[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<{ status: number; message: string } | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  // Transient one-time reveal state (cleared immediately on close)
  const [revealed, setRevealed] = useState<{ apiKey: string; prefix: string } | null>(null);
  const [revokingId, setRevokingId] = useState<string | null>(null);

  const load = useCallback(async () => {
    if (!hydrated) return;
    if (demoMode) {
      setError(null);
      setKeys(DEMO_KEYS);
      setLoaded(true);
      return;
    }
    if (!adminApiKey) {
      setKeys([]);
      setLoaded(false);
      setError(null);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const res = await fetchAPIKeys(gatewayUrl, adminApiKey);
      setKeys(res.data ?? []);
      setLoaded(true);
    } catch (err) {
      setLoaded(false);
      if (err instanceof GatewayApiError) {
        setError({ status: err.status, message: err.message });
      } else {
        setError({ status: 0, message: "Failed to load virtual API keys." });
      }
    } finally {
      setLoading(false);
    }
  }, [hydrated, demoMode, gatewayUrl, adminApiKey]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleCreate = async (payload: CreateAPIKeyPayload) => {
    if (demoMode) {
      setCreateError("Exit Demo Preview and connect to a live gateway to create real keys.");
      return;
    }
    setCreating(true);
    setCreateError(null);
    try {
      const created = await createAPIKey(gatewayUrl, adminApiKey, payload);
      setCreateOpen(false);
      setRevealed({ apiKey: created.api_key, prefix: created.key_prefix });
      void load();
    } catch (err) {
      setCreateError(
        err instanceof GatewayApiError ? err.message : "Failed to create API key.",
      );
    } finally {
      setCreating(false);
    }
  };

  const handleRevoke = async (rec: APIKeyRecord) => {
    if (demoMode) return;
    if (!window.confirm(`Revoke key "${rec.name}" (${rec.key_prefix})? This cannot be undone.`)) {
      return;
    }
    setRevokingId(rec.id);
    try {
      const updated = await revokeAPIKey(gatewayUrl, adminApiKey, rec.id);
      setKeys((prev) => prev.map((k) => (k.id === updated.id ? updated : k)));
    } catch (err) {
      setError({
        status: err instanceof GatewayApiError ? err.status : 0,
        message: err instanceof Error ? err.message : "Failed to revoke key.",
      });
    } finally {
      setRevokingId(null);
    }
  };

  return (
    <>
      <div className="page-header">
        <div>
          <h1 className="page-title">Virtual API Keys</h1>
          <p className="page-subtitle">
            Manage hashed <code className="mono">sk-gw-*</code> keys, model scopes, RPM/TPM caps, monthly budgets, and PII policies.
          </p>
        </div>

        <div style={{ display: "flex", gap: 8 }}>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void load()}
            disabled={loading}
          >
            <RefreshCw size={14} />
            <span>Refresh</span>
          </button>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => {
              setCreateError(null);
              setCreateOpen(true);
            }}
            disabled={!adminApiKey && !demoMode}
            id="open-create-key-btn"
          >
            <Plus size={14} />
            <span>New Virtual Key</span>
          </button>
        </div>
      </div>

      {!demoMode && !adminApiKey && (
        <div className="card empty-state">
          <KeyRound size={28} color="var(--accent)" />
          <div style={{ fontSize: 15, fontWeight: 600, color: "var(--text-primary)" }}>
            Admin authentication required
          </div>
          <p style={{ margin: 0, maxWidth: 440, fontSize: 13 }}>
            Connect with your <code className="mono">ADMIN_API_KEY</code> to manage
            virtual keys via <code className="mono">/admin/keys</code>.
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

      {loaded && (
        <div className="card" style={{ padding: 0, overflow: "hidden" }}>
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Name / Tenant</th>
                  <th>Prefix</th>
                  <th>Status</th>
                  <th>Allowed Models</th>
                  <th>Rate Limits</th>
                  <th>Budget</th>
                  <th>PII Policy</th>
                  <th>Created</th>
                  <th style={{ textAlign: "right" }}>Actions</th>
                </tr>
              </thead>
              <tbody>
                {keys.length === 0 ? (
                  <tr>
                    <td colSpan={9} style={{ textAlign: "center", padding: 36, color: "var(--text-muted)" }}>
                      No virtual API keys created yet.
                    </td>
                  </tr>
                ) : (
                  keys.map((k) => (
                    <tr key={k.id}>
                      <td>
                        <div style={{ fontWeight: 550 }}>{k.name}</div>
                        <div className="mono" style={{ fontSize: 11, color: "var(--text-muted)" }}>
                          {k.tenant_id}
                        </div>
                      </td>
                      <td className="mono" style={{ fontSize: 12 }}>
                        {k.key_prefix}…
                      </td>
                      <td>
                        <KeyStatusBadge status={k.status} />
                      </td>
                      <td className="mono" style={{ fontSize: 11.5, color: "var(--text-secondary)" }}>
                        {k.allowed_models && k.allowed_models.length > 0
                          ? k.allowed_models.join(", ")
                          : "all models"}
                      </td>
                      <td className="tabular" style={{ fontSize: 12, color: "var(--text-secondary)" }}>
                        <div>{k.rpm_limit ? `${formatNumber(k.rpm_limit)} RPM` : "∞ RPM"}</div>
                        <div style={{ fontSize: 11, color: "var(--text-muted)" }}>
                          {k.tpm_limit ? `${formatNumber(k.tpm_limit)} TPM` : "∞ TPM"}
                        </div>
                      </td>
                      <td className="mono tabular" style={{ fontSize: 12 }}>
                        {formatMicroUSD(k.monthly_budget_micro_usd)}
                      </td>
                      <td>
                        <span className="badge badge-neutral mono">
                          {k.pii_policy || "default"}
                        </span>
                      </td>
                      <td className="tabular" style={{ fontSize: 12, color: "var(--text-muted)", whiteSpace: "nowrap" }}>
                        {formatTimestamp(k.created_at)}
                      </td>
                      <td style={{ textAlign: "right" }}>
                        {k.status === "active" ? (
                          <button
                            type="button"
                            className="btn btn-danger btn-sm"
                            disabled={revokingId === k.id || demoMode}
                            onClick={() => void handleRevoke(k)}
                          >
                            <Ban size={13} />
                            <span>{revokingId === k.id ? "Revoking..." : "Revoke"}</span>
                          </button>
                        ) : (
                          <span style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                            {k.revoked_at ? `Revoked ${formatTimestamp(k.revoked_at)}` : "Revoked"}
                          </span>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {createOpen && (
        <CreateKeyModal
          submitting={creating}
          error={createError}
          onSubmit={(p) => void handleCreate(p)}
          onClose={() => setCreateOpen(false)}
        />
      )}

      {revealed && (
        <RevealKeyModal
          apiKey={revealed.apiKey}
          prefix={revealed.prefix}
          onClose={() => setRevealed(null)}
        />
      )}
    </>
  );
}
