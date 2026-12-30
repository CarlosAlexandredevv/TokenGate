"use client";

import { useState } from "react";
import {
  formatCompactTokens,
  formatCostUSD,
  formatDurationMs,
  formatInteger,
  formatShortBucketTime,
} from "@/lib/format";
import type { TimeseriesBucket } from "@/lib/types";
import styles from "./Charts.module.css";

type MetricKey = "requests" | "cost_usd" | "latency_p95_ms" | "errors";

const METRIC_META: Record<
  MetricKey,
  { label: string; color: string; format: (v: number) => string }
> = {
  requests: {
    label: "Requests",
    color: "var(--accent)",
    format: (v) => formatInteger(v),
  },
  errors: {
    label: "Errors",
    color: "var(--danger)",
    format: (v) => formatInteger(v),
  },
  cost_usd: {
    label: "Cost (USD)",
    color: "var(--warning)",
    format: (v) => formatCostUSD(v),
  },
  latency_p95_ms: {
    label: "Latency P95",
    color: "var(--info)",
    format: (v) => formatDurationMs(v),
  },
};

export function TimeseriesChart({
  buckets,
  interval,
}: {
  buckets: TimeseriesBucket[];
  interval: string;
}) {
  const [metric, setMetric] = useState<MetricKey>("requests");
  const [activeIdx, setActiveIdx] = useState<number | null>(null);

  const meta = METRIC_META[metric];
  const width = 760;
  const height = 220;
  const padLeft = 58;
  const padRight = 16;
  const padTop = 16;
  const padBottom = 34;
  const plotW = width - padLeft - padRight;
  const plotH = height - padTop - padBottom;

  const values = buckets.map((b) => b[metric]);
  const maxVal = Math.max(...values, 0);
  const scaleMax = maxVal > 0 ? maxVal * 1.15 : 1;

  const yTicks = [0, 0.5, 1];
  const slotW = buckets.length > 0 ? plotW / buckets.length : plotW;
  const barW = Math.max(4, Math.min(28, slotW * 0.65));

  const activeBucket =
    activeIdx !== null && activeIdx >= 0 && activeIdx < buckets.length
      ? buckets[activeIdx]
      : null;

  return (
    <div className={styles.chartWrap}>
      <div className={styles.chartHeader}>
        <div className="segmented" role="tablist" aria-label="Timeseries metric">
          {(Object.keys(METRIC_META) as MetricKey[]).map((key) => (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={metric === key}
              className={`segmentBtn ${metric === key ? "segmentBtnActive" : ""}`}
              onClick={() => setMetric(key)}
            >
              {METRIC_META[key].label}
            </button>
          ))}
        </div>
        <span className="mono" style={{ fontSize: "0.75rem", color: "var(--text-muted)" }}>
          Bucket: {interval || "1h"}
        </span>
      </div>

      <svg
        viewBox={`0 0 ${width} ${height}`}
        className={styles.svgFrame}
        role="img"
        aria-label={`${meta.label} timeseries chart`}
        onMouseLeave={() => setActiveIdx(null)}
      >
        {yTicks.map((ratio) => {
          const y = padTop + plotH - ratio * plotH;
          const val = ratio * scaleMax;
          return (
            <g key={ratio}>
              <line
                x1={padLeft}
                x2={width - padRight}
                y1={y}
                y2={y}
                className={styles.gridLine}
              />
              <text
                x={padLeft - 8}
                y={y + 4}
                textAnchor="end"
                className={styles.axisLabel}
              >
                {metric === "cost_usd"
                  ? formatCostUSD(val)
                  : metric === "latency_p95_ms"
                    ? `${Math.round(val)}ms`
                    : formatCompactTokens(val)}
              </text>
            </g>
          );
        })}

        {buckets.map((bucket, idx) => {
          const val = bucket[metric];
          const barH = Math.max(val > 0 ? 2 : 0, (val / scaleMax) * plotH);
          const x = padLeft + idx * slotW + (slotW - barW) / 2;
          const y = padTop + plotH - barH;
          const showLabel =
            buckets.length <= 8 ||
            idx === 0 ||
            idx === buckets.length - 1 ||
            idx % Math.ceil(buckets.length / 6) === 0;

          return (
            <g key={`${bucket.timestamp}-${idx}`}>
              <rect
                x={x}
                y={y}
                width={barW}
                height={barH}
                rx={3}
                fill={meta.color}
                className={styles.barRect}
                opacity={activeIdx === null || activeIdx === idx ? 1 : 0.45}
                onMouseEnter={() => setActiveIdx(idx)}
              />
              {showLabel ? (
                <text
                  x={x + barW / 2}
                  y={height - 10}
                  textAnchor="middle"
                  className={styles.axisLabel}
                >
                  {formatShortBucketTime(bucket.timestamp, interval)}
                </text>
              ) : null}
            </g>
          );
        })}
      </svg>

      <div className={styles.tooltipBar}>
        {activeBucket ? (
          <>
            <span className="mono">{formatShortBucketTime(activeBucket.timestamp, interval)} UTC</span>
            <span className="mono">
              Req {formatInteger(activeBucket.requests)} · Err{" "}
              {formatInteger(activeBucket.errors)} · FB{" "}
              {formatInteger(activeBucket.fallbacks)} · Cost{" "}
              {formatCostUSD(activeBucket.cost_usd)} · P95{" "}
              {formatDurationMs(activeBucket.latency_p95_ms)}
            </span>
          </>
        ) : (
          <span>Hover a bar to inspect exact bucket values.</span>
        )}
      </div>
    </div>
  );
}

export interface BreakdownItem {
  label: string;
  value: number;
  secondary: string;
  toneColor?: string;
}

export function BreakdownBarList({
  items,
  emptyText = "No data",
}: {
  items: BreakdownItem[];
  emptyText?: string;
}) {
  if (items.length === 0) {
    return (
      <p style={{ margin: 0, fontSize: "0.85rem", color: "var(--text-muted)" }}>
        {emptyText}
      </p>
    );
  }
  const max = Math.max(...items.map((item) => item.value), 1);

  return (
    <div className={styles.breakdownList}>
      {items.map((item) => {
        const pct = Math.max(0, Math.min(100, (item.value / max) * 100));
        return (
          <div key={item.label} className={styles.breakdownRow}>
            <div className={styles.breakdownMeta}>
              <span className={`mono ${styles.breakdownName}`} title={item.label}>
                {item.label}
              </span>
              <span className={`mono ${styles.breakdownStats}`}>{item.secondary}</span>
            </div>
            <div className={styles.barTrack}>
              <div
                className={styles.barFill}
                style={{
                  width: `${pct}%`,
                  background: item.toneColor ?? "var(--accent)",
                }}
              />
            </div>
          </div>
        );
      })}
    </div>
  );
}
