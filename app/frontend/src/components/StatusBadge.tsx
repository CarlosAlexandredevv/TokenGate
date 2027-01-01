import type { CircuitState } from "@/lib/types";

export function StatusCodeBadge({ code }: { code: number }) {
  const cls =
    code >= 200 && code < 300
      ? "badge-ok"
      : code >= 500
        ? "badge-err"
        : code >= 400
          ? "badge-warn"
          : "badge-neutral";
  return <span className={`badge ${cls} mono tabular`}>{code}</span>;
}

export function PIIActionBadge({
  action,
  count,
}: {
  action?: string;
  count?: number;
}) {
  const norm = (action || "none").toLowerCase();
  if (norm === "blocked" || norm === "block") {
    return (
      <span className="badge badge-err">
        blocked{count ? ` (${count})` : ""}
      </span>
    );
  }
  if (norm === "redacted" || norm === "redact") {
    return (
      <span className="badge badge-warn">
        redacted{count ? ` (${count})` : ""}
      </span>
    );
  }
  return <span className="badge badge-neutral">{norm}</span>;
}

export function CircuitStateBadge({
  state,
  unavailable,
}: {
  state: CircuitState | string;
  unavailable?: boolean;
}) {
  if (unavailable) {
    return <span className="badge badge-neutral">unavailable</span>;
  }
  const s = state.toLowerCase();
  if (s === "closed") {
    return <span className="badge badge-ok">closed</span>;
  }
  if (s === "half-open") {
    return <span className="badge badge-warn">half-open</span>;
  }
  if (s === "open") {
    return <span className="badge badge-err">open</span>;
  }
  return <span className="badge badge-neutral">{state}</span>;
}

export function KeyStatusBadge({ status }: { status: "active" | "revoked" }) {
  return status === "active" ? (
    <span className="badge badge-ok">active</span>
  ) : (
    <span className="badge badge-err">revoked</span>
  );
}
