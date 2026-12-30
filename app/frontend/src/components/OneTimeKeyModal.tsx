"use client";

import { AlertTriangle, Check, Copy, X } from "lucide-react";
import { useEffect, useState } from "react";

export function OneTimeKeyModal({
  apiKey,
  keyName,
  onClose,
}: {
  apiKey: string | null;
  keyName: string;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    setCopied(false);
    if (!apiKey) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [apiKey, onClose]);

  if (!apiKey) return null;

  async function handleCopy() {
    if (!apiKey) return;
    try {
      await navigator.clipboard.writeText(apiKey);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return (
    <div
      className="modalBackdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="onetime-key-title"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modalDialog">
        <div className="modalHeader">
          <h2 id="onetime-key-title" className="modalTitle">
            API Key Created
          </h2>
          <button
            type="button"
            className="btn btnGhost btnSm"
            onClick={onClose}
            aria-label="Close secret key modal"
          >
            <X size={16} aria-hidden="true" />
          </button>
        </div>

        <div className="modalBody" style={{ display: "flex", flexDirection: "column", gap: "1rem" }}>
          <div
            style={{
              display: "flex",
              gap: "0.55rem",
              padding: "0.75rem 0.9rem",
              borderRadius: 8,
              border: "1px solid rgba(245, 158, 11, 0.35)",
              background: "var(--warning-subtle)",
              color: "var(--warning-text)",
              fontSize: "0.84rem",
              lineHeight: 1.45,
            }}
          >
            <AlertTriangle size={16} aria-hidden="true" style={{ flexShrink: 0, marginTop: 2 }} />
            <span>
              Copy your key for <strong>{keyName}</strong> now.{" "}
              <strong>You will not be able to view this key again.</strong>
            </span>
          </div>

          <div
            style={{
              display: "flex",
              alignItems: "center",
              gap: "0.5rem",
              padding: "0.65rem 0.8rem",
              borderRadius: 8,
              border: "1px solid var(--border-strong)",
              background: "var(--bg-input)",
            }}
          >
            <code
              className="mono"
              data-testid="onetime-api-key-value"
              style={{
                flex: 1,
                fontSize: "0.82rem",
                wordBreak: "break-all",
                color: "var(--text-primary)",
              }}
            >
              {apiKey}
            </code>
            <button type="button" className="btn btnSm" onClick={() => void handleCopy()}>
              {copied ? (
                <>
                  <Check size={14} aria-hidden="true" />
                  Copied
                </>
              ) : (
                <>
                  <Copy size={14} aria-hidden="true" />
                  Copy key
                </>
              )}
            </button>
          </div>
        </div>

        <div className="modalFooter">
          <button type="button" className="btn btnPrimary" onClick={onClose}>
            Done
          </button>
        </div>
      </div>
    </div>
  );
}
