"use client";

import { useState } from "react";
import { Check, Copy, ShieldAlert, X } from "lucide-react";
import { usdToMicroUSD } from "@/lib/format";
import type { CreateAPIKeyPayload, PIIPolicy } from "@/lib/types";

export function CreateKeyModal({
  submitting,
  error,
  onSubmit,
  onClose,
}: {
  submitting: boolean;
  error: string | null;
  onSubmit: (payload: CreateAPIKeyPayload) => void;
  onClose: () => void;
}) {
  const [tenantId, setTenantId] = useState("");
  const [name, setName] = useState("");
  const [modelsRaw, setModelsRaw] = useState("");
  const [rpm, setRpm] = useState("");
  const [tpm, setTpm] = useState("");
  const [budgetUSD, setBudgetUSD] = useState("");
  const [piiPolicy, setPiiPolicy] = useState<"" | PIIPolicy>("");
  const [expiresAt, setExpiresAt] = useState("");
  const [localError, setLocalError] = useState<string | null>(null);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setLocalError(null);

    if (!tenantId.trim() || !name.trim()) {
      setLocalError("Tenant ID and Key Name are required.");
      return;
    }

    const payload: CreateAPIKeyPayload = {
      tenant_id: tenantId.trim(),
      name: name.trim(),
    };

    const models = modelsRaw
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (models.length > 0) payload.allowed_models = models;

    if (rpm.trim()) {
      const n = Number(rpm);
      if (!Number.isInteger(n) || n <= 0) {
        setLocalError("RPM limit must be a positive integer.");
        return;
      }
      payload.rpm_limit = n;
    }
    if (tpm.trim()) {
      const n = Number(tpm);
      if (!Number.isInteger(n) || n <= 0) {
        setLocalError("TPM limit must be a positive integer.");
        return;
      }
      payload.tpm_limit = n;
    }
    if (budgetUSD.trim()) {
      const micro = usdToMicroUSD(budgetUSD);
      if (!micro) {
        setLocalError("Monthly budget (USD) must be a positive number.");
        return;
      }
      payload.monthly_budget_micro_usd = micro;
    }
    if (piiPolicy) payload.pii_policy = piiPolicy;
    if (expiresAt) {
      const d = new Date(expiresAt);
      if (Number.isNaN(d.getTime()) || d.getTime() <= Date.now()) {
        setLocalError("Expiration timestamp must be in the future.");
        return;
      }
      payload.expires_at = d.toISOString();
    }

    onSubmit(payload);
  };

  return (
    <div className="backdrop" role="dialog" aria-modal="true" aria-labelledby="create-key-title">
      <div className="modal">
        <div className="modal-header">
          <h2 id="create-key-title" className="card-title">
            Create Virtual API Key
          </h2>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={onClose}
            aria-label="Close"
          >
            <X size={16} />
          </button>
        </div>

        <form onSubmit={handleSubmit}>
          <div className="modal-body">
            {(localError || error) && (
              <div className="banner banner-err">{localError || error}</div>
            )}

            <div className="form-grid">
              <div className="field">
                <label className="field-label" htmlFor="ck-tenant">
                  Tenant ID *
                </label>
                <input
                  id="ck-tenant"
                  className="input mono"
                  value={tenantId}
                  onChange={(e) => setTenantId(e.target.value)}
                  placeholder="acme-prod"
                  required
                />
              </div>

              <div className="field">
                <label className="field-label" htmlFor="ck-name">
                  Key Name *
                </label>
                <input
                  id="ck-name"
                  className="input"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="Checkout Assistant"
                  required
                />
              </div>
            </div>

            <div className="field">
              <label className="field-label" htmlFor="ck-models">
                Allowed Models (comma-separated, empty = all)
              </label>
              <input
                id="ck-models"
                className="input mono"
                value={modelsRaw}
                onChange={(e) => setModelsRaw(e.target.value)}
                placeholder="gpt-4o-mini, claude-3-5-sonnet"
              />
            </div>

            <div className="form-grid">
              <div className="field">
                <label className="field-label" htmlFor="ck-rpm">
                  RPM Limit
                </label>
                <input
                  id="ck-rpm"
                  type="number"
                  min={1}
                  className="input tabular"
                  value={rpm}
                  onChange={(e) => setRpm(e.target.value)}
                  placeholder="120"
                />
              </div>

              <div className="field">
                <label className="field-label" htmlFor="ck-tpm">
                  TPM Limit
                </label>
                <input
                  id="ck-tpm"
                  type="number"
                  min={1}
                  className="input tabular"
                  value={tpm}
                  onChange={(e) => setTpm(e.target.value)}
                  placeholder="200000"
                />
              </div>
            </div>

            <div className="form-grid">
              <div className="field">
                <label className="field-label" htmlFor="ck-budget">
                  Monthly Budget (USD)
                </label>
                <input
                  id="ck-budget"
                  type="number"
                  min="0.01"
                  step="0.01"
                  className="input tabular"
                  value={budgetUSD}
                  onChange={(e) => setBudgetUSD(e.target.value)}
                  placeholder="50.00"
                />
              </div>

              <div className="field">
                <label className="field-label" htmlFor="ck-pii">
                  PII Policy Override
                </label>
                <select
                  id="ck-pii"
                  className="select"
                  value={piiPolicy}
                  onChange={(e) => setPiiPolicy(e.target.value as "" | PIIPolicy)}
                >
                  <option value="">Default gateway policy</option>
                  <option value="off">off</option>
                  <option value="block">block (HTTP 422)</option>
                  <option value="redact">redact (one-way)</option>
                </select>
              </div>
            </div>

            <div className="field">
              <label className="field-label" htmlFor="ck-expires">
                Expires At (optional)
              </label>
              <input
                id="ck-expires"
                type="datetime-local"
                className="input"
                value={expiresAt}
                onChange={(e) => setExpiresAt(e.target.value)}
              />
            </div>
          </div>

          <div className="modal-footer">
            <button type="button" className="btn" onClick={onClose}>
              Cancel
            </button>
            <button
              type="submit"
              className="btn btn-primary"
              disabled={submitting}
              id="submit-create-key"
            >
              {submitting ? "Creating..." : "Create Key"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export function RevealKeyModal({
  apiKey,
  prefix,
  onClose,
}: {
  apiKey: string;
  prefix: string;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(apiKey);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // Clipboard API unavailable
    }
  };

  return (
    <div className="backdrop" role="dialog" aria-modal="true" aria-labelledby="reveal-title">
      <div className="modal">
        <div className="modal-header">
          <h2 id="reveal-title" className="card-title">
            Virtual API Key Created
          </h2>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={onClose}
            aria-label="Close"
          >
            <X size={16} />
          </button>
        </div>

        <div className="modal-body">
          <div className="banner banner-warn">
            <span style={{ display: "flex", alignItems: "center", gap: 8 }}>
              <ShieldAlert size={16} style={{ flexShrink: 0 }} />
              Copy this key now. TokenGate stores only its cryptographic hash and
              will never show the plaintext again.
            </span>
          </div>

          <div className="field">
            <span className="field-label">
              Plaintext Key (<code className="mono">{prefix}</code>)
            </span>
            <pre className="code-box" style={{ userSelect: "all" }}>
              {apiKey}
            </pre>
          </div>

          <button
            type="button"
            className="btn btn-primary"
            onClick={handleCopy}
            id="copy-plaintext-key"
          >
            {copied ? <Check size={15} /> : <Copy size={15} />}
            <span>{copied ? "Copied to clipboard" : "Copy API Key"}</span>
          </button>
        </div>

        <div className="modal-footer">
          <button type="button" className="btn" onClick={onClose}>
            I Have Saved This Key
          </button>
        </div>
      </div>
    </div>
  );
}
