"use client";

import { AlertCircle, X } from "lucide-react";
import { useEffect } from "react";
import type { APIKeyRecord } from "@/lib/types";

export function RevokeKeyDialog({
  target,
  revoking,
  error,
  onCancel,
  onConfirm,
}: {
  target: APIKeyRecord | null;
  revoking: boolean;
  error: { message: string; requestId?: string } | null;
  onCancel: () => void;
  onConfirm: (key: APIKeyRecord) => void;
}) {
  useEffect(() => {
    if (!target) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !revoking) onCancel();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [target, revoking, onCancel]);

  if (!target) return null;

  return (
    <div
      className="modalBackdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="revoke-key-title"
      onClick={(e) => {
        if (e.target === e.currentTarget && !revoking) onCancel();
      }}
    >
      <div className="modalDialog" style={{ maxWidth: 440 }}>
        <div className="modalHeader">
          <h2 id="revoke-key-title" className="modalTitle">
            Revoke API key
          </h2>
          <button
            type="button"
            className="btn btnGhost btnSm"
            onClick={onCancel}
            disabled={revoking}
            aria-label="Close revoke dialog"
          >
            <X size={16} aria-hidden="true" />
          </button>
        </div>

        <div className="modalBody" style={{ display: "flex", flexDirection: "column", gap: "0.85rem" }}>
          <p style={{ margin: 0, fontSize: "0.9rem", color: "var(--text-secondary)", lineHeight: 1.5 }}>
            Revoking <strong style={{ color: "var(--text-primary)" }}>{target.name}</strong> (
            <code className="mono">{target.key_prefix}</code>) immediately blocks future requests
            using this key. This action cannot be undone.
          </p>

          {error ? (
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
                <div>{error.message}</div>
                {error.requestId ? (
                  <div className="mono" style={{ marginTop: "0.2rem" }}>
                    Request ID: {error.requestId}
                  </div>
                ) : null}
              </div>
            </div>
          ) : null}
        </div>

        <div className="modalFooter">
          <button type="button" className="btn" onClick={onCancel} disabled={revoking}>
            Cancel
          </button>
          <button
            type="button"
            className="btn btnDanger"
            disabled={revoking}
            onClick={() => onConfirm(target)}
          >
            {revoking ? "Revoking..." : "Confirm revoke"}
          </button>
        </div>
      </div>
    </div>
  );
}
