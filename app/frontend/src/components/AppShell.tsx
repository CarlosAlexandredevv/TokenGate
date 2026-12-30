"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  Activity,
  KeyRound,
  LogOut,
  Menu,
  Moon,
  Route,
  ScrollText,
  ShieldCheck,
  Sun,
  X,
} from "lucide-react";
import { useState, type ReactNode } from "react";
import { useAuth } from "./AuthBoundary";
import { useTheme } from "./ThemeProvider";
import styles from "./AppShell.module.css";

const NAV_ITEMS = [
  { href: "/", label: "Overview", icon: Activity },
  { href: "/logs", label: "Logs", icon: ScrollText },
  { href: "/routes", label: "Routes", icon: Route },
  { href: "/keys", label: "API Keys", icon: KeyRound },
] as const;

export function AppShell({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const { theme, toggleTheme } = useTheme();
  const { signOut } = useAuth();
  const [drawerOpen, setDrawerOpen] = useState(false);

  const isActive = (href: string) => {
    if (href === "/") return pathname === "/";
    return pathname === href || pathname.startsWith(`${href}/`);
  };

  return (
    <div className={styles.shell}>
      {drawerOpen ? (
        <div
          className={styles.backdrop}
          aria-hidden="true"
          onClick={() => setDrawerOpen(false)}
        />
      ) : null}

      <aside
        className={`${styles.sidebar} ${drawerOpen ? styles.sidebarOpen : ""}`}
        aria-label="Sidebar navigation"
      >
        <div className={styles.brand}>
          <span className={styles.logoMark} aria-hidden="true">
            <ShieldCheck size={18} />
          </span>
          <div className={styles.brandText}>
            <span className={styles.brandName}>TokenGate</span>
            <span className={styles.brandSub}>AI Gateway Console</span>
          </div>
          <button
            type="button"
            className="btn btnGhost btnSm"
            onClick={() => setDrawerOpen(false)}
            aria-label="Close navigation menu"
            style={{ marginLeft: "auto", display: drawerOpen ? "inline-flex" : "none" }}
          >
            <X size={16} aria-hidden="true" />
          </button>
        </div>

        <nav className={styles.nav} aria-label="Main navigation">
          {NAV_ITEMS.map(({ href, label, icon: Icon }) => {
            const active = isActive(href);
            return (
              <Link
                key={href}
                href={href}
                className={`${styles.navLink} ${active ? styles.navLinkActive : ""}`}
                aria-current={active ? "page" : undefined}
                onClick={() => setDrawerOpen(false)}
              >
                <Icon size={17} aria-hidden="true" />
                <span>{label}</span>
              </Link>
            );
          })}
        </nav>

        <div className={styles.sidebarFooter}>
          <button
            type="button"
            className={styles.footerBtn}
            onClick={toggleTheme}
            aria-label={`Switch to ${theme === "dark" ? "light" : "dark"} mode`}
          >
            {theme === "dark" ? (
              <Sun size={16} aria-hidden="true" />
            ) : (
              <Moon size={16} aria-hidden="true" />
            )}
            <span>{theme === "dark" ? "Light mode" : "Dark mode"}</span>
          </button>
          <button
            type="button"
            className={styles.footerBtn}
            onClick={() => void signOut()}
          >
            <LogOut size={16} aria-hidden="true" />
            <span>Sign out</span>
          </button>
        </div>
      </aside>

      <div className={styles.main}>
        <header className={styles.mobileBar}>
          <div style={{ display: "flex", alignItems: "center", gap: "0.55rem" }}>
            <span className={styles.logoMark} aria-hidden="true">
              <ShieldCheck size={16} />
            </span>
            <span className={styles.brandName}>TokenGate</span>
          </div>
          <button
            type="button"
            className="btn btnSm"
            onClick={() => setDrawerOpen(true)}
            aria-label="Open navigation menu"
          >
            <Menu size={16} aria-hidden="true" />
            Menu
          </button>
        </header>

        <main className={styles.content}>{children}</main>
      </div>
    </div>
  );
}
