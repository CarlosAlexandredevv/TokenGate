"use client";

import { AlertCircle, Lock, Moon, ShieldCheck, Sun } from "lucide-react";
import { useState, type FormEvent } from "react";
import { useTheme } from "@/components/ThemeProvider";
import styles from "./login.module.css";

export default function LoginPage() {
  const { theme, toggleTheme } = useTheme();
  const [apiKey, setApiKey] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const trimmed = apiKey.trim();
    if (!trimmed) {
      setError("Admin API key is required.");
      return;
    }

    setSubmitting(true);
    setError(null);
    try {
      const resp = await fetch("/api/auth/login", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-TokenGate-CSRF": "1",
        },
        body: JSON.stringify({ apiKey: trimmed }),
        cache: "no-store",
        credentials: "same-origin",
      });

      let payload: { error?: { message?: string } } | null = null;
      try {
        payload = (await resp.json()) as { error?: { message?: string } };
      } catch {
        payload = null;
      }

      if (!resp.ok) {
        setError(payload?.error?.message ?? "Sign in failed. Please try again.");
        setSubmitting(false);
        return;
      }

      // Clear plaintext key immediately before navigating.
      setApiKey("");
      window.location.assign("/");
    } catch {
      setError("Unable to reach dashboard server. Please try again.");
      setSubmitting(false);
    }
  }

  return (
    <div className={styles.page}>
      <div className={styles.topRight}>
        <button
          type="button"
          className="btn btnSm"
          onClick={toggleTheme}
          aria-label={`Switch to ${theme === "dark" ? "light" : "dark"} mode`}
        >
          {theme === "dark" ? (
            <Sun size={14} aria-hidden="true" />
          ) : (
            <Moon size={14} aria-hidden="true" />
          )}
          {theme === "dark" ? "Light" : "Dark"}
        </button>
      </div>

      <section className={styles.card} aria-labelledby="login-heading">
        <div className={styles.brandRow}>
          <span className={styles.logoMark} aria-hidden="true">
            <ShieldCheck size={20} />
          </span>
          <div>
            <h1 id="login-heading" className={styles.title}>
              TokenGate Console
            </h1>
            <p className={styles.subtitle}>Sign in with your gateway admin key</p>
          </div>
        </div>

        <form className={styles.form} onSubmit={(e) => void handleSubmit(e)} noValidate>
          <div>
            <label htmlFor="admin-api-key" className="fieldLabel">
              Admin API Key
            </label>
            <input
              id="admin-api-key"
              name="admin-api-key"
              type="password"
              autoComplete="off"
              spellCheck={false}
              className="input mono"
              placeholder="Enter ADMIN_API_KEY"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              disabled={submitting}
              aria-invalid={error ? true : undefined}
            />
          </div>

          {error ? (
            <div className={styles.errorBox} role="alert">
              <AlertCircle size={16} aria-hidden="true" style={{ flexShrink: 0, marginTop: 1 }} />
              <span>{error}</span>
            </div>
          ) : null}

          <button
            type="submit"
            className="btn btnPrimary"
            disabled={submitting}
            style={{ width: "100%" }}
          >
            {submitting ? "Verifying..." : "Sign in"}
          </button>
        </form>

        <div className={styles.securityNote}>
          <Lock size={14} aria-hidden="true" style={{ flexShrink: 0, marginTop: 2 }} />
          <span>
            Verified server-side against the gateway and sealed in an encrypted HttpOnly session
            cookie. Your key is never stored in browser storage.
          </span>
        </div>
      </section>
    </div>
  );
}
