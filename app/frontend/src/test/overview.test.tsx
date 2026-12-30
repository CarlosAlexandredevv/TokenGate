import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  formatCompactTokens,
  formatCostUSD,
  formatDurationMs,
  formatPct,
  formatRatePct,
} from "@/lib/format";
import { OverviewClient } from "@/components/OverviewClient";
import type { OverviewResult } from "@/lib/types";

function makeOverview(overrides: Partial<OverviewResult> = {}): OverviewResult {
  return {
    window: {
      from: "2026-12-29T00:00:00Z",
      to: "2026-12-30T00:00:00Z",
      preset: "24h",
      bucket_interval: "1h",
    },
    summary: {
      total_requests: 1200,
      error_count: 18,
      fallback_count: 24,
      error_rate: 0.015,
      fallback_rate: 0.02,
      total_cost_micro_usd: 12_500_000,
      total_cost_usd: 12.5,
      latency_p50_ms: 42,
      latency_p95_ms: 188,
      prompt_tokens: 150_000,
      completion_tokens: 50_000,
      total_tokens: 200_000,
      budget_summary: {
        billing_month: "2026-12",
        active_keys_with_budget: 4,
        total_budget_micro_usd: 100_000_000,
        total_budget_usd: 100,
        total_spent_micro_usd: 82_500_000,
        total_spent_usd: 82.5,
        utilization_pct: 82.5,
      },
    },
    breakdowns: {
      by_provider: [
        {
          provider: "openai-primary",
          requests: 1000,
          errors: 10,
          cost_micro_usd: 10_000_000,
          cost_usd: 10,
          latency_p95_ms: 180,
        },
      ],
      by_model: [
        {
          model: "gpt-4o-mini",
          requests: 1200,
          errors: 18,
          cost_micro_usd: 12_500_000,
          cost_usd: 12.5,
          total_tokens: 200_000,
        },
      ],
      by_status: [{ status_code: 200, status_class: "2xx", requests: 1182 }],
    },
    timeseries: [
      {
        timestamp: "2026-12-29T12:00:00Z",
        requests: 600,
        errors: 9,
        fallbacks: 12,
        cost_micro_usd: 6_250_000,
        cost_usd: 6.25,
        latency_p95_ms: 170,
        total_tokens: 100_000,
      },
      {
        timestamp: "2026-12-29T13:00:00Z",
        requests: 600,
        errors: 9,
        fallbacks: 12,
        cost_micro_usd: 6_250_000,
        cost_usd: 6.25,
        latency_p95_ms: 188,
        total_tokens: 100_000,
      },
    ],
    ...overrides,
  };
}

describe("Overview Dashboard (DOVW-01..04)", () => {
  it("DOVW-01 renders KPIs, budget progress, timeseries, breakdowns, and guards against stale out-of-order window responses", async () => {
    let resolve24h!: (r: Response) => void;
    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url.includes("window=24h")) {
        return new Promise<Response>((resolve) => {
          resolve24h = resolve;
        });
      }
      const data7d = makeOverview({
        window: {
          from: "2026-12-23T00:00:00Z",
          to: "2026-12-30T00:00:00Z",
          preset: "7d",
          bucket_interval: "6h",
        },
        summary: {
          ...makeOverview().summary,
          total_requests: 5432,
        },
      });
      return Promise.resolve(
        new Response(JSON.stringify(data7d), {
          status: 200,
          headers: { "X-Request-Id": "req-7d" },
        })
      );
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<OverviewClient />);
    fireEvent.click(screen.getByRole("button", { name: "7d" }));

    await waitFor(() => {
      expect(screen.getByText("5,432")).toBeInTheDocument();
    });
    expect(screen.getByText("1.50%")).toBeInTheDocument();
    expect(screen.getByText("2.00%")).toBeInTheDocument();
    expect(screen.getByText("42 ms / 188 ms")).toBeInTheDocument();
    expect(screen.getByText("82.50%")).toBeInTheDocument();
    expect(screen.getByText("openai-primary")).toBeInTheDocument();
    expect(screen.getByText("gpt-4o-mini")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: /requests timeseries chart/i })).toBeInTheDocument();

    // Now resolve the older 24h response late — it must NOT overwrite 7d data.
    resolve24h(
      new Response(JSON.stringify(makeOverview()), {
        status: 200,
        headers: { "X-Request-Id": "req-24h-late" },
      })
    );
    await waitFor(() => {
      expect(screen.getByText("5,432")).toBeInTheDocument();
    });
    expect(screen.queryByText("1,200")).not.toBeInTheDocument();
  });

  it("DOVW-02 displays zero-value KPIs and explicit empty state when total_requests is 0", async () => {
    const empty = makeOverview({
      summary: {
        ...makeOverview().summary,
        total_requests: 0,
        error_count: 0,
        fallback_count: 0,
        error_rate: 0,
        fallback_rate: 0,
        total_cost_micro_usd: 0,
        total_cost_usd: 0,
        latency_p50_ms: 0,
        latency_p95_ms: 0,
        prompt_tokens: 0,
        completion_tokens: 0,
        total_tokens: 0,
      },
      breakdowns: { by_provider: [], by_model: [], by_status: [] },
      timeseries: [],
    });
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify(empty), { status: 200 }))
    );

    render(<OverviewClient />);
    await waitFor(() => {
      expect(screen.getByText("No telemetry recorded in this window")).toBeInTheDocument();
    });
    expect(document.body.textContent).not.toMatch(/NaN|Infinity/);
  });

  it("DOVW-03 renders error banner with X-Request-Id and retries on click", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            error: { code: "storage_unavailable", message: "analytics storage is unavailable" },
          }),
          { status: 503, headers: { "X-Request-Id": "req-ovw-503" } }
        )
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify(makeOverview()), {
          status: 200,
          headers: { "X-Request-Id": "req-ovw-retry" },
        })
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<OverviewClient />);
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("analytics storage is unavailable");
    });
    expect(screen.getByText(/req-ovw-503/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    await waitFor(() => {
      expect(screen.getByText("1,200")).toBeInTheDocument();
    });
  });

  it("DOVW-04 formats micro-USD/USD costs, rates, percentages, durations, and compact tokens consistently", () => {
    expect(formatCostUSD(0)).toBe("$0.00");
    expect(formatCostUSD(0.000123)).toBe("$0.000123");
    expect(formatCostUSD(0.005)).toBe("$0.005");
    expect(formatCostUSD(0.25)).toBe("$0.25");
    expect(formatCostUSD(12.5)).toBe("$12.50");
    expect(formatRatePct(0.0325)).toBe("3.25%");
    expect(formatPct(82.5)).toBe("82.50%");
    expect(formatDurationMs(145.6)).toBe("146 ms");
    expect(formatDurationMs(null)).toBe("—");
    expect(formatCompactTokens(850)).toBe("850");
    expect(formatCompactTokens(1250)).toBe("1.3K");
    expect(formatCompactTokens(2_400_000)).toBe("2.4M");
  });
});
