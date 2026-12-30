"use client";

import { AlertCircle, X } from "lucide-react";
import { useEffect, useState, type FormEvent } from "react";
import { ApiError, apiFetch } from "@/lib/api-client";
import {
  EMPTY_CREATE_KEY_FORM,
  validateCreateKeyInput,
  type CreateKeyFormInput,
} from "@/lib/keys";
import type { CreateAPIKeyResponse } from "@/lib/types";

export function CreateKeyModal({
  open,
  onClose,
  onCreated,
}: {
  open: boolean;
  onClose: () => void;
  onCreated: (created: CreateAPIKeyResponse) => void;
}) {
  const [form, setForm] = useState<CreateKeyFormInput>(EMPTY_CREATE_KEY_FORM);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [apiError, setApiError] = useState<{ message: string; requestId?: string } | null>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !submitting) onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, submitting, onClose]);

  if (!open) return null;

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const validation = validateCreateKeyInput(form);
    if (!validation.ok) {
      setFieldErrors(validation.fieldErrors);
      return;
    }

    setFieldErrors({});
    setApiError(null);
    setSubmitting(true);
    try {
      const { data } = await apiFetch<CreateAPIKeyResponse>("/api/admin/keys", {
        method: "POST",
        body: JSON.stringify(validation.payload),
      });
      setForm(EMPTY_CREATE_KEY_FORM);
      onCreated(data);
    } catch (err) {
      // Keep user form inputs intact on API error (DKEY-05).
      if (err instanceof ApiError) {
        if (err.status === 401) return;
        setApiError({ message: err.message, requestId: err.requestId });
      } else {
        setApiError({ message: "Network error while creating API key." });
      }
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      className="modalBackdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="create-key-title"
      onClick={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div className="modalDialog">
        <div className="modalHeader">
          <h2 id="create-key-title" className="modalTitle">
            Create API key
          </h2>
          <button
            type="button"
            className="btn btnGhost btnSm"
            onClick={onClose}
            disabled={submitting}
            aria-label="Close create key dialog"
          >
            <X size={16} aria-hidden="true" />
          </button>
        </div>

        <form onSubmit={(e) => void handleSubmit(e)} noValidate>
          <div className="modalBody" style={{ display: "grid", gap: "0.95rem" }}>
            {apiError ? (
              <div
                role="alert"
                style={{
                  display: "flex",
                  gap: "0.5rem",
                  padding: "0.65rem 0.85rem",
                  borderRadius: 8,
                  border: "1px solid rgba(239,68,68,0.35)",
                  background: "var(--danger-subtle)",
                  color: "var(--danger-text)",
                  fontSize: "0.82rem",
                }}
              >
                <AlertCircle size={16} aria-hidden="true" style={{ flexShrink: 0, marginTop: 1 }} />
                <div>
                  <div>{apiError.message}</div>
                  {apiError.requestId ? (
                    <div className="mono" style={{ marginTop: "0.2rem", opacity: 0.9 }}>
                      Request ID: {apiError.requestId}
                    </div>
                  ) : null}
                </div>
              </div>
            ) : null}

            <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: "0.75rem" }}>
              <div>
                <label htmlFor="key-tenant-id" className="fieldLabel">
                  Tenant ID *
                </label>
                <input
                  id="key-tenant-id"
                  className="input mono"
                  placeholder="tenant-acme"
                  value={form.tenant_id}
                  onChange={(e) => setForm({ ...form, tenant_id: e.target.value })}
                  disabled={submitting}
                />
                {fieldErrors.tenant_id ? <p className="fieldError">{fieldErrors.tenant_id}</p> : null}
              </div>

              <div>
                <label htmlFor="key-name" className="fieldLabel">
                  Key Name *
                </label>
                <input
                  id="key-name"
                  className="input"
                  placeholder="Production app"
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  disabled={submitting}
                />
                {fieldErrors.name ? <p className="fieldError">{fieldErrors.name}</p> : null}
              </div>
            </div>

            <div>
              <label htmlFor="key-allowed-models" className="fieldLabel">
                Allowed Models
              </label>
              <textarea
                id="key-allowed-models"
                className="textarea mono"
                placeholder="gpt-4o-mini, claude-3-5-haiku (leave blank for all)"
                value={form.allowed_models}
                onChange={(e) => setForm({ ...form, allowed_models: e.target.value })}
                disabled={submitting}
              />
              {fieldErrors.allowed_models ? (
                <p className="fieldError">{fieldErrors.allowed_models}</p>
              ) : (
                <p className="fieldHint">Comma or newline separated. Max 100 entries.</p>
              )}
            </div>

            <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: "0.75rem" }}>
              <div>
                <label htmlFor="key-rpm-limit" className="fieldLabel">
                  RPM Limit
                </label>
                <input
                  id="key-rpm-limit"
                  className="input mono"
                  placeholder="60"
                  inputMode="numeric"
                  value={form.rpm_limit}
                  onChange={(e) => setForm({ ...form, rpm_limit: e.target.value })}
                  disabled={submitting}
                />
                {fieldErrors.rpm_limit ? <p className="fieldError">{fieldErrors.rpm_limit}</p> : null}
              </div>

              <div>
                <label htmlFor="key-tpm-limit" className="fieldLabel">
                  TPM Limit
                </label>
                <input
                  id="key-tpm-limit"
                  className="input mono"
                  placeholder="100000"
                  inputMode="numeric"
                  value={form.tpm_limit}
                  onChange={(e) => setForm({ ...form, tpm_limit: e.target.value })}
                  disabled={submitting}
                />
                {fieldErrors.tpm_limit ? <p className="fieldError">{fieldErrors.tpm_limit}</p> : null}
              </div>
            </div>

            <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: "0.75rem" }}>
              <div>
                <label htmlFor="key-budget-usd" className="fieldLabel">
                  Monthly Budget (USD)
                </label>
                <input
                  id="key-budget-usd"
                  className="input mono"
                  placeholder="25.00"
                  inputMode="decimal"
                  value={form.monthly_budget_usd}
                  onChange={(e) => setForm({ ...form, monthly_budget_usd: e.target.value })}
                  disabled={submitting}
                />
                {fieldErrors.monthly_budget_usd ? (
                  <p className="fieldError">{fieldErrors.monthly_budget_usd}</p>
                ) : null}
              </div>

              <div>
                <label htmlFor="key-pii-policy" className="fieldLabel">
                  PII Policy
                </label>
                <select
                  id="key-pii-policy"
                  className="select"
                  value={form.pii_policy}
                  onChange={(e) => setForm({ ...form, pii_policy: e.target.value })}
                  disabled={submitting}
                >
                  <option value="">Gateway default</option>
                  <option value="off">off</option>
                  <option value="redact">redact</option>
                  <option value="block">block</option>
                </select>
                {fieldErrors.pii_policy ? <p className="fieldError">{fieldErrors.pii_policy}</p> : null}
              </div>
            </div>

            <div>
              <label htmlFor="key-expires-at" className="fieldLabel">
                Expires At (RFC3339)
              </label>
              <input
                id="key-expires-at"
                className="input mono"
                placeholder="2027-12-31T23:59:59Z"
                value={form.expires_at}
                onChange={(e) => setForm({ ...form, expires_at: e.target.value })}
                disabled={submitting}
              />
              {fieldErrors.expires_at ? <p className="fieldError">{fieldErrors.expires_at}</p> : null}
            </div>
          </div>

          <div className="modalFooter">
            <button
              type="button"
              className="btn"
              onClick={onClose}
              disabled={submitting}
            >
              Cancel
            </button>
            <button
              type="submit"
              className="btn btnPrimary"
              disabled={submitting}
            >
              {submitting ? "Creating..." : "Create API key"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
