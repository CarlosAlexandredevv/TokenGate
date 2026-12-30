"use client";

import { KeyRound, Plus, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { ApiError, apiFetch } from "@/lib/api-client";
import { formatInteger, formatMicroUSDAsUSD, formatTimestamp } from "@/lib/format";
import { sanitizeKeyRecord } from "@/lib/sanitize";
import type {
  APIKeyListResponse,
  APIKeyRecord,
  CreateAPIKeyResponse,
} from "@/lib/types";
import { CreateKeyModal } from "./CreateKeyModal";
import { OneTimeKeyModal } from "./OneTimeKeyModal";
import { RevokeKeyDialog } from "./RevokeKeyDialog";
import { EmptyState, ErrorBanner, LoadingSkeleton } from "./StateBlocks";
import { StatusBadge, piiActionTone } from "./StatusBadge";

export function KeysClient() {
  const [tenantInput, setTenantInput] = useState("");
  const [appliedTenant, setAppliedTenant] = useState("");
  const [keys, setKeys] = useState<APIKeyRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<{ message: string; requestId?: string } | null>(null);

  const [createOpen, setCreateOpen] = useState(false);
  // Plaintext key exists strictly in ephemeral state while OneTimeKeyModal is open (N2 / DKEY-03).
  const [oneTimeSecret, setOneTimeSecret] = useState<{ apiKey: string; name: string } | null>(null);

  const [revokeTarget, setRevokeTarget] = useState<APIKeyRecord | null>(null);
  const [revoking, setRevoking] = useState(false);
  const [revokeError, setRevokeError] = useState<{ message: string; requestId?: string } | null>(null);

  const abortRef = useRef<AbortController | null>(null);

  const loadKeys = useCallback(async (tenantId: string) => {
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;

    setLoading(true);
    setError(null);
    const trimmed = tenantId.trim();
    const qs = trimmed ? `?tenant_id=${encodeURIComponent(trimmed)}` : "";
    try {
      const { data } = await apiFetch<APIKeyListResponse>(`/api/admin/keys${qs}`, {
        signal: controller.signal,
      });
      // Strip any unexpected fields defensively before storing in state (N2 / N3).
      setKeys((data.data ?? []).map(sanitizeKeyRecord));
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (err instanceof ApiError) {
        if (err.status === 401) return;
        setError({ message: err.message, requestId: err.requestId });
      } else {
        setError({ message: "Network error while loading API keys." });
      }
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadKeys(appliedTenant);
    return () => {
      abortRef.current?.abort();
    };
  }, [appliedTenant, loadKeys]);

  // Wipe ephemeral secret on unmount as defense-in-depth.
  useEffect(() => {
    return () => {
      setOneTimeSecret(null);
    };
  }, []);

  function handleFilterSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setAppliedTenant(tenantInput.trim());
  }

  function handleCreated(created: CreateAPIKeyResponse) {
    setCreateOpen(false);
    setOneTimeSecret({ apiKey: created.api_key, name: created.name });
    // Refresh metadata list without storing plaintext api_key in list state.
    void loadKeys(appliedTenant);
  }

  const handleCloseOneTime = useCallback(() => {
    setOneTimeSecret(null);
  }, []);

  async function handleConfirmRevoke(target: APIKeyRecord) {
    setRevoking(true);
    setRevokeError(null);
    try {
      const { data } = await apiFetch<APIKeyRecord>(
        `/api/admin/keys/${encodeURIComponent(target.id)}/revoke`,
        { method: "POST" }
      );
      const safe = sanitizeKeyRecord(data);
      setKeys((prev) => prev.map((item) => (item.id === safe.id ? safe : item)));
      setRevokeTarget(null);
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 401) return;
        setRevokeError({ message: err.message, requestId: err.requestId });
      } else {
        setRevokeError({ message: "Network error while revoking API key." });
      }
    } finally {
      setRevoking(false);
    }
  }

  return (
    <section>
      <div className="pageHeader">
        <div>
          <h1 className="pageTitle">API Keys</h1>
          <p className="pageSubtitle">
            Manage multi-tenant virtual keys, rate limits, monthly budgets, and PII policies.
          </p>
        </div>
        <div className="toolbar">
          <button
            type="button"
            className="btn btnSm"
            onClick={() => void loadKeys(appliedTenant)}
            disabled={loading}
          >
            <RefreshCw size={14} aria-hidden="true" />
            Refresh
          </button>
          <button
            type="button"
            className="btn btnPrimary btnSm"
            onClick={() => setCreateOpen(true)}
          >
            <Plus size={14} aria-hidden="true" />
            Create API key
          </button>
        </div>
      </div>

      <div className="card" style={{ marginBottom: "1.15rem" }}>
        <form
          className="cardBody"
          onSubmit={handleFilterSubmit}
          style={{ display: "flex", flexWrap: "wrap", alignItems: "flex-end", gap: "0.75rem" }}
        >
          <div style={{ flex: "1 1 240px", maxWidth: 360 }}>
            <label htmlFor="keys-tenant-filter" className="fieldLabel">
              Filter by Tenant ID
            </label>
            <input
              id="keys-tenant-filter"
              className="input mono"
              placeholder="tenant-acme"
              value={tenantInput}
              onChange={(e) => setTenantInput(e.target.value)}
            />
          </div>
          <div style={{ display: "flex", gap: "0.5rem" }}>
            <button type="submit" className="btn btnSm">
              Filter
            </button>
            {appliedTenant ? (
              <button
                type="button"
                className="btn btnGhost btnSm"
                onClick={() => {
                  setTenantInput("");
                  setAppliedTenant("");
                }}
              >
                Clear
              </button>
            ) : null}
          </div>
        </form>
      </div>

      {error ? (
        <div style={{ marginBottom: "1.15rem" }}>
          <ErrorBanner
            title="Failed to load API keys"
            message={error.message}
            requestId={error.requestId}
            onRetry={() => void loadKeys(appliedTenant)}
          />
        </div>
      ) : null}

      <div className="card">
        {loading && keys.length === 0 ? (
          <div className="cardBody">
            <LoadingSkeleton rows={5} />
          </div>
        ) : keys.length === 0 ? (
          <EmptyState
            icon={<KeyRound size={20} />}
            title="No virtual API keys found"
            description={
              appliedTenant
                ? `No keys matched tenant "${appliedTenant}".`
                : "Create your first virtual API key to authorize client applications."
            }
            action={
              <button
                type="button"
                className="btn btnPrimary btnSm"
                onClick={() => setCreateOpen(true)}
              >
                <Plus size={14} aria-hidden="true" />
                Create API key
              </button>
            }
          />
        ) : (
          <div className="tableScroll">
            <table className="dataTable">
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Tenant</th>
                  <th>Prefix</th>
                  <th>Status</th>
                  <th>Models</th>
                  <th>RPM / TPM</th>
                  <th>Monthly Budget</th>
                  <th>PII Policy</th>
                  <th>Created</th>
                  <th>Expires / Revoked</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {keys.map((key) => (
                  <tr key={key.id}>
                    <td style={{ fontWeight: 500 }}>{key.name}</td>
                    <td className="mono">{key.tenant_id}</td>
                    <td className="mono">{key.key_prefix}</td>
                    <td>
                      <StatusBadge tone={key.status === "active" ? "success" : "danger"} dot>
                        {key.status}
                      </StatusBadge>
                    </td>
                    <td className="mono">
                      {key.allowed_models.length === 0 ? "all" : key.allowed_models.join(", ")}
                    </td>
                    <td className="mono">
                      {key.rpm_limit !== null ? formatInteger(key.rpm_limit) : "default"} /{" "}
                      {key.tpm_limit !== null ? formatInteger(key.tpm_limit) : "default"}
                    </td>
                    <td className="mono">
                      {key.monthly_budget_micro_usd !== null
                        ? formatMicroUSDAsUSD(key.monthly_budget_micro_usd)
                        : "unlimited"}
                    </td>
                    <td>
                      <StatusBadge tone={piiActionTone(key.pii_policy ?? undefined)}>
                        {key.pii_policy ?? "default"}
                      </StatusBadge>
                    </td>
                    <td className="mono">{formatTimestamp(key.created_at)}</td>
                    <td className="mono">
                      {key.revoked_at
                        ? `Revoked: ${formatTimestamp(key.revoked_at)}`
                        : key.expires_at
                          ? `Exp: ${formatTimestamp(key.expires_at)}`
                          : "—"}
                    </td>
                    <td>
                      {key.status === "active" ? (
                        <button
                          type="button"
                          className="btn btnDangerOutline btnSm"
                          onClick={() => {
                            setRevokeError(null);
                            setRevokeTarget(key);
                          }}
                        >
                          Revoke
                        </button>
                      ) : (
                        <span style={{ fontSize: "0.78rem", color: "var(--text-muted)" }}>—</span>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <CreateKeyModal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        onCreated={handleCreated}
      />

      <OneTimeKeyModal
        apiKey={oneTimeSecret?.apiKey ?? null}
        keyName={oneTimeSecret?.name ?? ""}
        onClose={handleCloseOneTime}
      />

      <RevokeKeyDialog
        target={revokeTarget}
        revoking={revoking}
        error={revokeError}
        onCancel={() => {
          if (!revoking) setRevokeTarget(null);
        }}
        onConfirm={(target) => void handleConfirmRevoke(target)}
      />
    </section>
  );
}
