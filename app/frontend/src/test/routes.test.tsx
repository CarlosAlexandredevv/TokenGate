import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { RoutesClient } from "@/components/RoutesClient";
import type { AdminRoutesResponse } from "@/lib/types";

function makeRoutes(overrides: Partial<AdminRoutesResponse> = {}): AdminRoutesResponse {
  return {
    attempt_timeout_ms: 8000,
    circuit_breaker_config: {
      failure_threshold: 5,
      cooldown_ms: 30000,
      half_open_max_probes: 1,
      probe_lease_ms: 5000,
    },
    routes: [
      {
        id: "default",
        pattern: "*",
        fallback_chain: ["openai-primary", "anthropic-backup", "mock-fallback"],
        targets: [
          {
            name: "openai-primary",
            type: "openai-compatible",
            model: "gpt-4o-mini",
            base_url: "https://api.openai.com/v1",
            priority: 1,
            has_api_key: true,
            circuit_breaker: {
              provider: "openai-primary",
              state: "closed",
              failures: 1,
              failure_threshold: 5,
              cooldown_ms: 30000,
            },
          },
          {
            name: "anthropic-backup",
            type: "openai-compatible",
            model: "claude-3-5-haiku",
            base_url: "https://api.anthropic.com/v1",
            priority: 2,
            has_api_key: true,
            circuit_breaker: {
              provider: "anthropic-backup",
              state: "open",
              failures: 5,
              failure_threshold: 5,
              cooldown_ms: 30000,
              open_until: "2026-12-30T12:00:00Z",
            },
          },
          {
            name: "mock-fallback",
            type: "mock",
            model: "mock-gpt",
            priority: 3,
            has_api_key: false,
            circuit_breaker: {
              provider: "mock-fallback",
              state: "half-open",
              failures: 3,
              failure_threshold: 5,
              cooldown_ms: 30000,
              probe_until: "2026-12-30T12:05:00Z",
              unavailable: true,
            },
          },
        ],
      },
    ],
    ...overrides,
  };
}

describe("Routes & Circuit Breakers (DRTE-01..03)", () => {
  it("DRTE-01 renders global policy metadata and ordered fallback chain targets", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify(makeRoutes()), { status: 200 }))
    );

    render(<RoutesClient />);
    await waitFor(() => {
      expect(screen.getAllByText("openai-primary").length).toBeGreaterThanOrEqual(1);
    });
    expect(screen.getByText("8000 ms")).toBeInTheDocument();
    expect(screen.getByText("5000 ms")).toBeInTheDocument();
    expect(screen.getByText("30.0s")).toBeInTheDocument();
    expect(screen.getByText("#1")).toBeInTheDocument();
    expect(screen.getByText("#2")).toBeInTheDocument();
    expect(screen.getByText("#3")).toBeInTheDocument();
    expect(screen.getAllByText("API key configured")).toHaveLength(2);
    expect(screen.getByText("No API key")).toBeInTheDocument();
  });

  it("DRTE-02 displays closed/open/half-open states, unavailable warning, and strips secret fields", async () => {
    const raw = makeRoutes();
    const leaky = {
      ...raw,
      routes: [
        {
          ...raw.routes[0],
          targets: [
            {
              ...raw.routes[0].targets[0],
              api_key: "sk-provider-LEAK-SECRET",
            },
            ...raw.routes[0].targets.slice(1),
          ],
        },
      ],
    };
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify(leaky), { status: 200 }))
    );

    render(<RoutesClient />);
    await waitFor(() => {
      expect(screen.getByText("Breaker state unavailable")).toBeInTheDocument();
    });
    expect(screen.getByText("closed")).toBeInTheDocument();
    expect(screen.getByText("open")).toBeInTheDocument();
    expect(screen.getByText("half-open")).toBeInTheDocument();
    expect(screen.getByText(/2026-12-30 12:00:00 UTC/)).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("sk-provider-LEAK-SECRET");
  });

  it("DRTE-03 displays empty state when no targets exist and error banner with retry", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: { message: "redis timeout" } }), {
          status: 503,
          headers: { "X-Request-Id": "req-rte-503" },
        })
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify(makeRoutes({ routes: [{ id: "default", pattern: "*", fallback_chain: [], targets: [] }] })),
          { status: 200 }
        )
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<RoutesClient />);
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("redis timeout");
    });
    expect(screen.getByText(/req-rte-503/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    await waitFor(() => {
      expect(screen.getByText("No provider routes configured")).toBeInTheDocument();
    });
  });
});
