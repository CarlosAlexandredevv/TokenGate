import { AlertTriangle, Inbox, RefreshCw } from "lucide-react";
import type { ReactNode } from "react";
import styles from "./StateBlocks.module.css";

export function LoadingSkeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className={styles.skeletonGrid} role="status" aria-label="Loading">
      {Array.from({ length: rows }).map((_, i) => (
        <div
          key={i}
          className={`skeleton ${styles.skeletonRow}`}
          style={{ width: i === rows - 1 ? "72%" : "100%" }}
        />
      ))}
    </div>
  );
}

export function EmptyState({
  title,
  description,
  icon,
  action,
}: {
  title: string;
  description?: string;
  icon?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className={styles.box}>
      <div className={styles.iconWrap} aria-hidden="true">
        {icon ?? <Inbox size={20} />}
      </div>
      <h3 className={styles.title}>{title}</h3>
      {description ? <p className={styles.description}>{description}</p> : null}
      {action ? <div className={styles.action}>{action}</div> : null}
    </div>
  );
}

export function ErrorBanner({
  title = "Unable to load data",
  message,
  requestId,
  onRetry,
}: {
  title?: string;
  message: string;
  requestId?: string;
  onRetry?: () => void;
}) {
  return (
    <div className={styles.errorBanner} role="alert">
      <div className={styles.errorLeft}>
        <AlertTriangle size={18} className={styles.errorIcon} aria-hidden="true" />
        <div>
          <p className={styles.errorTitle}>{title}</p>
          <p className={styles.errorMessage}>{message}</p>
          {requestId ? (
            <span className={`mono ${styles.reqId}`}>Request ID: {requestId}</span>
          ) : null}
        </div>
      </div>
      {onRetry ? (
        <button type="button" className="btn btnSm" onClick={onRetry}>
          <RefreshCw size={14} aria-hidden="true" />
          Retry
        </button>
      ) : null}
    </div>
  );
}
