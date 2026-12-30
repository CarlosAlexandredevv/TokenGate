"use client";

import { useEffect, useRef } from "react";

export const AUTO_REFRESH_INTERVAL_MS = 30_000;

export function useAutoRefresh(
  enabled: boolean,
  onTick: () => void,
  intervalMs: number = AUTO_REFRESH_INTERVAL_MS
): void {
  const onTickRef = useRef(onTick);
  onTickRef.current = onTick;

  useEffect(() => {
    if (!enabled) return;

    let timer: ReturnType<typeof setInterval> | null = null;

    const start = () => {
      if (timer !== null) return;
      timer = setInterval(() => {
        if (document.visibilityState === "hidden") return;
        onTickRef.current();
      }, intervalMs);
    };

    const stop = () => {
      if (timer !== null) {
        clearInterval(timer);
        timer = null;
      }
    };

    const handleVisibilityChange = () => {
      if (document.visibilityState === "hidden") {
        stop();
      } else {
        start();
      }
    };

    if (document.visibilityState !== "hidden") {
      start();
    }
    document.addEventListener("visibilitychange", handleVisibilityChange);

    return () => {
      stop();
      document.removeEventListener("visibilitychange", handleVisibilityChange);
    };
  }, [enabled, intervalMs]);
}

export function AutoRefreshToggle({
  enabled,
  onToggle,
  onTick,
  intervalMs = AUTO_REFRESH_INTERVAL_MS,
}: {
  enabled: boolean;
  onToggle: (next: boolean) => void;
  onTick: () => void;
  intervalMs?: number;
}) {
  useAutoRefresh(enabled, onTick, intervalMs);

  return (
    <button
      type="button"
      className={`btn btnSm ${enabled ? "btnPrimary" : ""}`}
      aria-pressed={enabled}
      onClick={() => onToggle(!enabled)}
    >
      Auto-refresh (30s): {enabled ? "On" : "Off"}
    </button>
  );
}
