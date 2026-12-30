import styles from "./StatusBadge.module.css";

export type BadgeTone = "success" | "info" | "warning" | "danger" | "neutral";

export function StatusBadge({
  tone = "neutral",
  dot = false,
  mono = false,
  children,
}: {
  tone?: BadgeTone;
  dot?: boolean;
  mono?: boolean;
  children: React.ReactNode;
}) {
  return (
    <span className={`${styles.badge} ${styles[tone]} ${mono ? "mono" : ""}`}>
      {dot ? <span className={styles.dot} aria-hidden="true" /> : null}
      {children}
    </span>
  );
}

export function httpStatusTone(code: number): BadgeTone {
  if (code >= 200 && code < 300) return "success";
  if (code >= 400 && code < 500) return "warning";
  if (code >= 500) return "danger";
  return "neutral";
}

export function breakerStateTone(state: string): BadgeTone {
  if (state === "closed") return "success";
  if (state === "half-open") return "warning";
  if (state === "open") return "danger";
  return "neutral";
}

export function piiActionTone(action?: string): BadgeTone {
  if (!action || action === "none" || action === "off") return "neutral";
  if (action === "redacted" || action === "redact") return "warning";
  if (action === "blocked" || action === "block") return "danger";
  return "neutral";
}
