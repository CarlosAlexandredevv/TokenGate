"use client";

import { useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  Activity,
  FlaskConical,
  GitFork,
  KeyRound,
  Menu,
  ScrollText,
  Settings,
  X,
} from "lucide-react";
import { useSession } from "@/lib/session";

const NAV_ITEMS = [
  { href: "/", label: "Overview", icon: Activity, section: "Observability" },
  { href: "/logs", label: "Trace Logs", icon: ScrollText, section: "Observability" },
  { href: "/keys", label: "API Keys", icon: KeyRound, section: "Governance" },
  { href: "/routes", label: "Routes & Breakers", icon: GitFork, section: "Governance" },
  { href: "/sandbox", label: "Sandbox", icon: FlaskConical, section: "Interactive" },
];

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const {
    gatewayUrl,
    adminApiKey,
    demoMode,
    settingsOpen,
    setSettingsOpen,
    setDemoMode,
  } = useSession();
  const [mobileOpen, setMobileOpen] = useState(false);

  const isSandbox = pathname === "/sandbox";
  const statusDot = demoMode
    ? "dot-warn"
    : adminApiKey
      ? "dot-ok"
      : "dot-muted";
  const statusLabel = demoMode
    ? "Demo Preview"
    : adminApiKey
      ? "Admin Connected"
      : "Key Not Set";

  const sections = ["Observability", "Governance", "Interactive"];

  return (
    <div className="app-shell">
      <div
        className={`sidebar-overlay ${mobileOpen ? "open" : ""}`}
        onClick={() => setMobileOpen(false)}
      />

      <aside className={`sidebar ${mobileOpen ? "open" : ""}`}>
        <div className="sidebar-brand">
          <div className="brand-mark">TG</div>
          <div>
            <div className="brand-name">TokenGate</div>
            <div className="brand-sub">AI Gateway Control</div>
          </div>
        </div>

        <nav className="sidebar-nav" aria-label="Main navigation">
          {sections.map((section) => (
            <div key={section}>
              <div className="nav-section-label">{section}</div>
              {NAV_ITEMS.filter((item) => item.section === section).map((item) => {
                const Icon = item.icon;
                const active =
                  item.href === "/"
                    ? pathname === "/"
                    : pathname.startsWith(item.href);
                return (
                  <Link
                    key={item.href}
                    href={item.href}
                    className={`nav-link ${active ? "active" : ""}`}
                    onClick={() => setMobileOpen(false)}
                  >
                    <Icon size={16} strokeWidth={1.8} />
                    <span>{item.label}</span>
                  </Link>
                );
              })}
            </div>
          ))}
        </nav>

        <div className="sidebar-footer">
          <div className="connection-card">
            <div className="connection-row">
              <span style={{ display: "flex", alignItems: "center", gap: 7, fontWeight: 550 }}>
                <span className={`dot ${statusDot}`} />
                {statusLabel}
              </span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                style={{ padding: "0 6px", height: 24 }}
                onClick={() => setSettingsOpen(true)}
                aria-label="Open connection settings"
              >
                <Settings size={14} />
              </button>
            </div>
            <div
              className="mono"
              style={{
                fontSize: 11,
                color: "var(--text-muted)",
                overflow: "hidden",
                textOverflow: "ellipsis",
                whiteSpace: "nowrap",
              }}
              title={gatewayUrl}
            >
              {gatewayUrl}
            </div>
          </div>
        </div>
      </aside>

      <div className="main-column">
        <header className="topbar">
          <div className="topbar-left">
            <button
              type="button"
              className="btn btn-ghost btn-sm mobile-menu-btn"
              onClick={() => setMobileOpen((v) => !v)}
              aria-label="Toggle menu"
            >
              <Menu size={18} />
            </button>
            <span className="mono" style={{ fontSize: 12, color: "var(--text-muted)" }}>
              {pathname === "/" ? "overview" : pathname.slice(1)}
            </span>
          </div>

          <div className="topbar-right">
            {!isSandbox && (
              <button
                type="button"
                className={`btn btn-sm ${demoMode ? "btn-primary" : ""}`}
                onClick={() => setDemoMode(!demoMode)}
                id="toggle-demo-mode"
              >
                {demoMode ? "Exit Demo Preview" : "Demo Preview"}
              </button>
            )}
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => setSettingsOpen(true)}
              id="open-settings-btn"
            >
              <Settings size={14} />
              <span>Connection</span>
            </button>
          </div>
        </header>

        <main className="page-content">
          {demoMode && !isSandbox && (
            <div className="banner banner-warn" role="status">
              <span>
                <strong>Demo Preview active:</strong> displaying deterministic
                sample data instead of live gateway telemetry.
              </span>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setSettingsOpen(true)}
              >
                Connect Live Gateway
              </button>
            </div>
          )}
          {children}
        </main>
      </div>

      {settingsOpen && <ConnectionModal onClose={() => setSettingsOpen(false)} />}
    </div>
  );
}

function ConnectionModal({ onClose }: { onClose: () => void }) {
  const { gatewayUrl, adminApiKey, saveConnection, clearCredentials } = useSession();
  const [urlDraft, setUrlDraft] = useState(gatewayUrl);
  const [keyDraft, setKeyDraft] = useState(adminApiKey);
  const [persist, setPersist] = useState(true);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    saveConnection(urlDraft, keyDraft, persist);
    onClose();
  };

  return (
    <div className="backdrop" role="dialog" aria-modal="true" aria-labelledby="conn-title">
      <div className="modal">
        <div className="modal-header">
          <h2 id="conn-title" className="card-title">
            Gateway Connection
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
            <div className="field">
              <label className="field-label" htmlFor="gateway-url-input">
                Gateway Base URL
              </label>
              <input
                id="gateway-url-input"
                type="url"
                className="input mono"
                value={urlDraft}
                onChange={(e) => setUrlDraft(e.target.value)}
                placeholder="http://localhost:8080"
                required
              />
              <span style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                Ensure this frontend origin is listed in{" "}
                <code className="mono">CORS_ALLOWED_ORIGINS</code>.
              </span>
            </div>

            <div className="field">
              <label className="field-label" htmlFor="admin-key-input">
                ADMIN_API_KEY
              </label>
              <input
                id="admin-key-input"
                type="password"
                className="input mono"
                value={keyDraft}
                onChange={(e) => setKeyDraft(e.target.value)}
                placeholder="Required for /admin/* endpoints"
                autoComplete="off"
              />
              <span style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                Sent only as <code className="mono">Authorization: Bearer</code>{" "}
                to admin routes. Never sent to Sandbox requests or logged.
              </span>
            </div>

            <label
              style={{
                display: "flex",
                alignItems: "center",
                gap: 8,
                fontSize: 12.5,
                color: "var(--text-secondary)",
                cursor: "pointer",
              }}
            >
              <input
                type="checkbox"
                checked={persist}
                onChange={(e) => setPersist(e.target.checked)}
              />
              Keep key in browser <code className="mono">sessionStorage</code> for
              this tab only
            </label>
          </div>

          <div className="modal-footer">
            {adminApiKey && (
              <button
                type="button"
                className="btn btn-danger btn-sm"
                style={{ marginRight: "auto" }}
                onClick={() => {
                  clearCredentials();
                  setKeyDraft("");
                }}
              >
                Clear Key
              </button>
            )}
            <button type="button" className="btn" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="btn btn-primary" id="save-conn-btn">
              Save Connection
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
