"use client";

import { useState } from "react";
import {
  ArrowRight,
  FlaskConical,
  Play,
  RotateCcw,
  ShieldAlert,
  Sparkles,
} from "lucide-react";
import { sendSandboxRequest, type SandboxExecutionResult } from "@/lib/api";
import { formatLatency } from "@/lib/format";
import { useSession } from "@/lib/session";
import type { PIIPolicy } from "@/lib/types";
import {
  CircuitStateBadge,
  PIIActionBadge,
  StatusCodeBadge,
} from "@/components/StatusBadge";

const PRESETS: Array<{
  label: string;
  prompt: string;
  model?: string;
  injectError?: 0 | 429 | 500;
  enableFallback?: boolean;
  piiPolicy?: PIIPolicy;
  latencyMs?: number;
}> = [
  {
    label: "Normal request",
    prompt: "Summarize why an AI gateway reduces tail latency and cost.",
    injectError: 0,
    enableFallback: true,
    piiPolicy: "off",
    latencyMs: 120,
  },
  {
    label: "Synthetic PII (redact)",
    prompt:
      "Send receipt to maria.silva@example.com for CPF 52998224725 regarding order #4821.",
    injectError: 0,
    enableFallback: true,
    piiPolicy: "redact",
    latencyMs: 50,
  },
  {
    label: "Synthetic PII (block 422)",
    prompt:
      "Customer email joao@example.com with CPF 52998224725 requested a refund.",
    injectError: 0,
    enableFallback: true,
    piiPolicy: "block",
    latencyMs: 0,
  },
  {
    label: "Primary 500 + Fallback",
    prompt: "Trigger a primary outage and watch sandbox-fallback take over.",
    injectError: 500,
    enableFallback: true,
    piiPolicy: "off",
    latencyMs: 150,
  },
];

export default function SandboxPage() {
  const { gatewayUrl } = useSession();

  // Prompt text stays strictly in transient React state (never persisted to storage)
  const [prompt, setPrompt] = useState(PRESETS[0].prompt);
  const [model, setModel] = useState("gpt-4o-mini");
  const [latencyMs, setLatencyMs] = useState(120);
  const [injectError, setInjectError] = useState<0 | 429 | 500>(0);
  const [piiPolicy, setPiiPolicy] = useState<PIIPolicy>("off");
  const [enableFallback, setEnableFallback] = useState(true);
  const [stream, setStream] = useState(true);

  const [running, setRunning] = useState(false);
  const [streamText, setStreamText] = useState("");
  const [liveTTFT, setLiveTTFT] = useState<number | null>(null);
  const [result, setResult] = useState<SandboxExecutionResult | null>(null);
  const [tab, setTab] = useState<"output" | "raw">("output");

  const runRequest = async (resetBreaker = false) => {
    if (!prompt.trim() || running) return;
    setRunning(true);
    setStreamText("");
    setLiveTTFT(null);
    setResult(null);

    const exec = await sendSandboxRequest(
      gatewayUrl,
      {
        model,
        messages: [{ role: "user", content: prompt }],
        stream,
        sandbox: {
          latency_ms: latencyMs,
          inject_error: injectError,
          enable_fallback: enableFallback,
          pii_policy: piiPolicy,
          ...(resetBreaker ? { reset_breaker: true } : {}),
        },
      },
      (textSoFar, ttft) => {
        setStreamText(textSoFar);
        if (ttft !== null) setLiveTTFT(ttft);
      },
    );

    setResult(exec);
    if (exec.content) setStreamText(exec.content);
    if (exec.ttftMs !== null) setLiveTTFT(exec.ttftMs);
    setRunning(false);
  };

  const hdr = result?.headers ?? {};
  const piiAction = hdr["x-gateway-pii-action"] || "";
  const piiCount = Number(hdr["x-gateway-pii-count"] || 0);
  const circuitState = hdr["x-gateway-circuit-state"] || "";
  const usedProvider = hdr["x-gateway-provider"] || "";
  const fallbackCount = Number(hdr["x-gateway-fallback-count"] || 0);
  const skippedOpen = Number(hdr["x-gateway-skipped-open"] || 0);

  const piiTone =
    piiAction === "blocked"
      ? "err"
      : piiAction === "redacted"
        ? "warn"
        : result
          ? "ok"
          : "";
  const primaryTone =
    circuitState === "open"
      ? "err"
      : fallbackCount > 0 || injectError > 0
        ? "warn"
        : usedProvider === "sandbox-primary"
          ? "ok"
          : "";
  const fallbackTone =
    usedProvider === "sandbox-fallback" ? "ok" : "";

  const headerEntries = Object.entries(hdr);

  return (
    <>
      <div className="page-header">
        <div>
          <h1 className="page-title">Interactive Sandbox</h1>
          <p className="page-subtitle">
            Public Mock-Provider workbench for fault injection, fallback chains, circuit breakers, PII guardrails, and SSE streaming.
          </p>
        </div>

        <span className="badge badge-info" style={{ gap: 6, padding: "4px 10px" }}>
          <FlaskConical size={13} /> Mock-only · Zero real provider cost
        </span>
      </div>

      <div className="sandbox-grid">
        {/* Left: Controls & Composer */}
        <section className="card" style={{ display: "flex", flexDirection: "column", gap: 14 }}>
          <div>
            <div className="field-label" style={{ marginBottom: 7 }}>
              Quick Scenarios
            </div>
            <div className="chip-row">
              {PRESETS.map((p) => (
                <button
                  key={p.label}
                  type="button"
                  className="chip"
                  onClick={() => {
                    setPrompt(p.prompt);
                    if (p.injectError !== undefined) setInjectError(p.injectError);
                    if (p.enableFallback !== undefined) setEnableFallback(p.enableFallback);
                    if (p.piiPolicy !== undefined) setPiiPolicy(p.piiPolicy);
                    if (p.latencyMs !== undefined) setLatencyMs(p.latencyMs);
                  }}
                >
                  <Sparkles size={11} style={{ marginRight: 4, verticalAlign: "-1px" }} />
                  {p.label}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <label className="field-label" htmlFor="sb-prompt">
              User Prompt
            </label>
            <textarea
              id="sb-prompt"
              className="textarea"
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              placeholder="Enter a test prompt (try a synthetic CPF or email)..."
            />
          </div>

          <div className="field">
            <label className="field-label" htmlFor="sb-model">
              Model
            </label>
            <select
              id="sb-model"
              className="select mono"
              value={model}
              onChange={(e) => setModel(e.target.value)}
            >
              <option value="gpt-4o-mini">gpt-4o-mini</option>
              <option value="gpt-4o">gpt-4o</option>
              <option value="claude-3-5-sonnet">claude-3-5-sonnet</option>
              <option value="gemini-2.0-flash">gemini-2.0-flash</option>
            </select>
          </div>

          <div className="field">
            <div className="breakdown-top">
              <label className="field-label" htmlFor="sb-latency">
                Injected Primary Latency
              </label>
              <span className="mono tabular" style={{ fontSize: 12, color: "var(--accent)" }}>
                {latencyMs}ms
              </span>
            </div>
            <input
              id="sb-latency"
              type="range"
              min={0}
              max={2000}
              step={50}
              className="range"
              value={latencyMs}
              onChange={(e) => setLatencyMs(Number(e.target.value))}
            />
          </div>

          <div className="form-grid">
            <div className="field">
              <span className="field-label">Inject Error</span>
              <div className="segmented" style={{ width: "100%" }}>
                {([0, 429, 500] as const).map((code) => (
                  <button
                    key={code}
                    type="button"
                    style={{ flex: 1 }}
                    className={injectError === code ? "active" : ""}
                    onClick={() => setInjectError(code)}
                  >
                    {code === 0 ? "None" : code}
                  </button>
                ))}
              </div>
            </div>

            <div className="field">
              <span className="field-label">PII Guardrail</span>
              <div className="segmented" style={{ width: "100%" }}>
                {(["off", "block", "redact"] as const).map((pol) => (
                  <button
                    key={pol}
                    type="button"
                    style={{ flex: 1 }}
                    className={piiPolicy === pol ? "active" : ""}
                    onClick={() => setPiiPolicy(pol)}
                  >
                    {pol}
                  </button>
                ))}
              </div>
            </div>
          </div>

          <div className="switch-row">
            <div>
              <div style={{ fontSize: 13, fontWeight: 550 }}>Enable Fallback Chain</div>
              <div style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                Fail over to <code className="mono">sandbox-fallback</code> on 429/500/open breaker
              </div>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={enableFallback}
              className={`switch-btn ${enableFallback ? "on" : ""}`}
              onClick={() => setEnableFallback((v) => !v)}
            />
          </div>

          <div className="switch-row">
            <div>
              <div style={{ fontSize: 13, fontWeight: 550 }}>SSE Streaming</div>
              <div style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                Stream chunks via <code className="mono">text/event-stream</code> & measure TTFT
              </div>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={stream}
              className={`switch-btn ${stream ? "on" : ""}`}
              onClick={() => setStream((v) => !v)}
            />
          </div>

          <div style={{ display: "flex", gap: 8, paddingTop: 4 }}>
            <button
              type="button"
              className="btn btn-primary"
              style={{ flex: 1 }}
              disabled={running || !prompt.trim()}
              onClick={() => void runRequest(false)}
              id="sandbox-send-btn"
            >
              <Play size={14} />
              <span>{running ? "Running..." : "Send Request"}</span>
            </button>

            <button
              type="button"
              className="btn"
              disabled={running}
              onClick={() => void runRequest(true)}
              title="Send request with sandbox.reset_breaker=true"
            >
              <RotateCcw size={14} />
              <span>Reset Breaker</span>
            </button>
          </div>

          <div style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
            Target: <code className="mono">POST {gatewayUrl}/sandbox/chat/completions</code>{" "}
            (no <code className="mono">Authorization</code> header sent).
          </div>
        </section>

        {/* Right: Pipeline, Output, Headers */}
        <section style={{ display: "flex", flexDirection: "column", gap: 16 }}>
          <div className="card">
            <div className="card-header">
              <h2 className="card-title">Execution Pipeline</h2>
              {circuitState && <CircuitStateBadge state={circuitState} />}
            </div>

            <div className="pipeline">
              <div className={`pipeline-node ${result ? "ok" : ""}`}>
                <span style={{ fontSize: 11, color: "var(--text-muted)" }}>1. Edge</span>
                <strong style={{ fontSize: 12.5 }}>Client</strong>
                <span className="mono" style={{ fontSize: 11, color: "var(--text-secondary)" }}>
                  {stream ? "SSE" : "JSON"}
                </span>
              </div>
              <ArrowRight size={14} className="pipeline-arrow" />

              <div className={`pipeline-node ${piiTone}`}>
                <span style={{ fontSize: 11, color: "var(--text-muted)" }}>2. Guardrail</span>
                <strong style={{ fontSize: 12.5 }}>PII Engine</strong>
                <span style={{ fontSize: 11 }}>
                  <PIIActionBadge action={piiAction || piiPolicy} count={piiCount} />
                </span>
              </div>
              <ArrowRight size={14} className="pipeline-arrow" />

              <div className={`pipeline-node ${primaryTone}`}>
                <span style={{ fontSize: 11, color: "var(--text-muted)" }}>3. Primary</span>
                <strong className="mono" style={{ fontSize: 12 }}>sandbox-primary</strong>
                <span style={{ fontSize: 11, color: "var(--text-secondary)" }}>
                  {circuitState ? `breaker: ${circuitState}` : `err: ${injectError || "none"}`}
                </span>
              </div>
              <ArrowRight size={14} className="pipeline-arrow" />

              <div className={`pipeline-node ${fallbackTone}`}>
                <span style={{ fontSize: 11, color: "var(--text-muted)" }}>4. Fallback</span>
                <strong className="mono" style={{ fontSize: 12 }}>sandbox-fallback</strong>
                <span style={{ fontSize: 11, color: "var(--text-secondary)" }}>
                  {usedProvider === "sandbox-fallback"
                    ? `used (fb:${fallbackCount}, skip:${skippedOpen})`
                    : enableFallback
                      ? "standby"
                      : "disabled"}
                </span>
              </div>
            </div>
          </div>

          <div className="card" style={{ display: "flex", flexDirection: "column", gap: 12 }}>
            <div className="card-header" style={{ marginBottom: 0 }}>
              <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                <h2 className="card-title">Response</h2>
                {result && <StatusCodeBadge code={result.status || 0} />}
                {result && (
                  <span className="mono tabular" style={{ fontSize: 11.5, color: "var(--text-muted)" }}>
                    {formatLatency(result.totalLatencyMs)}
                    {liveTTFT !== null ? ` · TTFT ${formatLatency(liveTTFT)}` : ""}
                  </span>
                )}
              </div>

              <div className="segmented">
                <button
                  type="button"
                  className={tab === "output" ? "active" : ""}
                  onClick={() => setTab("output")}
                >
                  Output
                </button>
                <button
                  type="button"
                  className={tab === "raw" ? "active" : ""}
                  onClick={() => setTab("raw")}
                >
                  Raw Payload
                </button>
              </div>
            </div>

            {result && !result.ok && (
              <div className="banner banner-err">
                <span style={{ display: "flex", alignItems: "center", gap: 8 }}>
                  <ShieldAlert size={16} style={{ flexShrink: 0 }} />
                  <span>
                    <strong>
                      {result.status === 404
                        ? "Sandbox disabled (SANDBOX_ENABLED=false)"
                        : result.status === 422
                          ? "Blocked by PII Guardrail (422)"
                          : result.status === 429
                            ? "Rate limit or injected 429"
                            : result.status === 503
                              ? "Circuit breaker open (503)"
                              : `Error ${result.status || ""}`}
                      :
                    </strong>{" "}
                    {result.errorMessage}
                    {hdr["retry-after"] ? ` (Retry-After: ${hdr["retry-after"]}s)` : ""}
                  </span>
                </span>
              </div>
            )}

            {tab === "output" ? (
              <div className="output-box">
                {running && !streamText
                  ? "Waiting for first token from sandbox..."
                  : streamText || (
                      <span style={{ color: "var(--text-muted)" }}>
                        Send a request to inspect live output, fallback behavior, and PII redaction.
                      </span>
                    )}
              </div>
            ) : (
              <pre className="code-box" style={{ minHeight: 120, whiteSpace: "pre-wrap" }}>
                {result?.rawBody || "// No response captured yet"}
              </pre>
            )}
          </div>

          <div className="card" style={{ padding: 0, overflow: "hidden" }}>
            <div className="card-header" style={{ padding: "14px 18px 10px", marginBottom: 0 }}>
              <h2 className="card-title">Gateway Response Headers</h2>
              <span className="card-meta mono">X-Gateway-* / X-RateLimit-*</span>
            </div>

            {headerEntries.length === 0 ? (
              <div style={{ padding: "0 18px 18px", fontSize: 12.5, color: "var(--text-muted)" }}>
                Response headers will appear here after sending a request.
              </div>
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Header</th>
                      <th>Value</th>
                    </tr>
                  </thead>
                  <tbody>
                    {headerEntries.map(([k, v]) => (
                      <tr key={k}>
                        <td className="mono" style={{ fontSize: 12, color: "var(--accent)" }}>
                          {k}
                        </td>
                        <td className="mono" style={{ fontSize: 12 }}>
                          {v}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </section>
      </div>
    </>
  );
}
