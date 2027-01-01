import type { TimeseriesBucket } from "@/lib/types";
import { formatBucketLabel, formatCompactNumber, formatLatency } from "@/lib/format";

export function TimeseriesVolumeChart({
  data,
  interval,
}: {
  data: TimeseriesBucket[];
  interval: string;
}) {
  if (data.length === 0) {
    return (
      <div className="empty-state" style={{ padding: "32px 12px" }}>
        No telemetry buckets for this time window.
      </div>
    );
  }

  const width = 640;
  const height = 210;
  const pad = { top: 14, right: 12, bottom: 28, left: 42 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;

  const maxReq = Math.max(1, ...data.map((d) => d.requests));
  const xAt = (i: number) =>
    pad.left + (data.length === 1 ? plotW / 2 : (i / (data.length - 1)) * plotW);
  const yAt = (v: number) => pad.top + plotH - (v / maxReq) * plotH;

  const reqPoints = data.map((d, i) => `${xAt(i)},${yAt(d.requests)}`).join(" ");
  const errPoints = data.map((d, i) => `${xAt(i)},${yAt(d.errors)}`).join(" ");
  const fbPoints = data.map((d, i) => `${xAt(i)},${yAt(d.fallbacks)}`).join(" ");

  const areaPath = `M ${xAt(0)},${pad.top + plotH} L ${data
    .map((d, i) => `${xAt(i)},${yAt(d.requests)}`)
    .join(" L ")} L ${xAt(data.length - 1)},${pad.top + plotH} Z`;

  const yTicks = [0, 0.5, 1].map((t) => ({
    val: Math.round(maxReq * t),
    y: pad.top + plotH - t * plotH,
  }));

  const labelStep = Math.max(1, Math.floor(data.length / 5));

  return (
    <div style={{ width: "100%" }}>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        style={{ width: "100%", height: "auto", display: "block" }}
        role="img"
        aria-label="Request volume, fallbacks, and errors over time"
      >
        <defs>
          <linearGradient id="tgArea" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="#38bdf8" stopOpacity="0.22" />
            <stop offset="100%" stopColor="#38bdf8" stopOpacity="0.0" />
          </linearGradient>
        </defs>

        {yTicks.map((t) => (
          <g key={t.val}>
            <line
              x1={pad.left}
              x2={width - pad.right}
              y1={t.y}
              y2={t.y}
              stroke="rgba(255,255,255,0.07)"
              strokeDasharray="3 3"
            />
            <text
              x={pad.left - 8}
              y={t.y + 4}
              textAnchor="end"
              fill="#6e7989"
              fontSize="10.5"
            >
              {formatCompactNumber(t.val)}
            </text>
          </g>
        ))}

        <path d={areaPath} fill="url(#tgArea)" />
        <polyline
          fill="none"
          stroke="#38bdf8"
          strokeWidth="2"
          strokeLinejoin="round"
          points={reqPoints}
        />
        <polyline
          fill="none"
          stroke="#f59e0b"
          strokeWidth="1.6"
          strokeLinejoin="round"
          points={fbPoints}
        />
        <polyline
          fill="none"
          stroke="#f87171"
          strokeWidth="1.6"
          strokeLinejoin="round"
          points={errPoints}
        />

        {data.map((d, i) => {
          if (i % labelStep !== 0 && i !== data.length - 1) return null;
          return (
            <text
              key={d.timestamp}
              x={xAt(i)}
              y={height - 8}
              textAnchor="middle"
              fill="#6e7989"
              fontSize="10"
            >
              {formatBucketLabel(d.timestamp, interval)}
            </text>
          );
        })}
      </svg>

      <div
        style={{
          display: "flex",
          gap: 16,
          fontSize: 11.5,
          color: "var(--text-secondary)",
          marginTop: 6,
        }}
      >
        <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
          <span className="dot" style={{ background: "#38bdf8" }} /> Requests
        </span>
        <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
          <span className="dot" style={{ background: "#f59e0b" }} /> Fallbacks
        </span>
        <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
          <span className="dot" style={{ background: "#f87171" }} /> Errors
        </span>
      </div>
    </div>
  );
}

export function LatencyBarChart({
  data,
  interval,
}: {
  data: TimeseriesBucket[];
  interval: string;
}) {
  if (data.length === 0) {
    return (
      <div className="empty-state" style={{ padding: "32px 12px" }}>
        No latency buckets for this time window.
      </div>
    );
  }

  const width = 440;
  const height = 210;
  const pad = { top: 14, right: 10, bottom: 28, left: 42 };
  const plotW = width - pad.left - pad.right;
  const plotH = height - pad.top - pad.bottom;

  const maxLat = Math.max(30, ...data.map((d) => d.latency_p95_ms));
  const barGap = 3;
  const barW = Math.max(3, plotW / data.length - barGap);
  const targetY = pad.top + plotH - (30 / maxLat) * plotH;
  const labelStep = Math.max(1, Math.floor(data.length / 4));

  return (
    <div style={{ width: "100%" }}>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        style={{ width: "100%", height: "auto", display: "block" }}
        role="img"
        aria-label="P95 gateway latency trend"
      >
        {[0, 0.5, 1].map((t) => {
          const val = Math.round(maxLat * t);
          const y = pad.top + plotH - t * plotH;
          return (
            <g key={t}>
              <line
                x1={pad.left}
                x2={width - pad.right}
                y1={y}
                y2={y}
                stroke="rgba(255,255,255,0.06)"
              />
              <text
                x={pad.left - 8}
                y={y + 4}
                textAnchor="end"
                fill="#6e7989"
                fontSize="10"
              >
                {formatLatency(val)}
              </text>
            </g>
          );
        })}

        {data.map((d, i) => {
          const h = Math.max(2, (d.latency_p95_ms / maxLat) * plotH);
          const x = pad.left + i * (plotW / data.length);
          const y = pad.top + plotH - h;
          const overTarget = d.latency_p95_ms > 30;
          return (
            <g key={d.timestamp}>
              <rect
                x={x}
                y={y}
                width={barW}
                height={h}
                rx={2}
                fill={overTarget ? "#f59e0b" : "#34d399"}
                opacity={0.85}
              >
                <title>
                  {`${formatBucketLabel(d.timestamp, interval)}: ${d.latency_p95_ms}ms`}
                </title>
              </rect>
              {(i % labelStep === 0 || i === data.length - 1) && (
                <text
                  x={x + barW / 2}
                  y={height - 8}
                  textAnchor="middle"
                  fill="#6e7989"
                  fontSize="9.5"
                >
                  {formatBucketLabel(d.timestamp, interval)}
                </text>
              )}
            </g>
          );
        })}

        <line
          x1={pad.left}
          x2={width - pad.right}
          y1={targetY}
          y2={targetY}
          stroke="rgba(245,158,11,0.55)"
          strokeDasharray="4 4"
        />
      </svg>

      <div
        style={{
          display: "flex",
          justifyContent: "space-between",
          fontSize: 11.5,
          color: "var(--text-muted)",
          marginTop: 6,
        }}
      >
        <span>Dashed line: 30ms P95 overhead target</span>
        <span>Green &lt;= 30ms · Amber &gt; 30ms</span>
      </div>
    </div>
  );
}
