import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { DEFAULT_LOGS_FILTERS, buildLogsQuery } from "@/lib/logs";
import { LogsClient } from "@/components/LogsClient";
import type { LogEntry, LogsPage } from "@/lib/types";

function makeEntry(overrides: Record<string, unknown> = {}): LogEntry {
  return {
    event_id: "evt-1",
    request_id: "req-100",
    timestamp: "2026-12-30T10:00:00Z",
    tenant_id: "tenant-acme",
    api_key_id: "key-1",
    api_key_prefix: "sk-gw-abc123",
    provider: "openai-primary",
    model: "gpt-4o-mini",
    stream: true,
    status_code: 200,
    outcome: "success",
    prompt_tokens: 100,
    completion_tokens: 50,
    total_tokens: 150,
    usage_source: "provider",
    cost_micro_usd: 1500,
    cost_usd: 0.0015,
    latency_ms: 210,
    ttft_ms: 65,
    fallback_used: true,
    fallback_count: 1,
    skipped_open_count: 1,
    pii_action: "redacted",
    pii_entities_count: 2,
    pii_types: ["CPF", "EMAIL"],
    ...overrides,
  } as LogEntry;
}

function makePage(entries: LogEntry[], offset = 0, total = entries.length, hasMore = false): LogsPage {
  return {
    data: entries,
    pagination: { limit: 50, offset, total, has_more: hasMore },
  };
}

describe("Telemetry Logs (DLOG-01..04)", () => {
  it("DLOG-01 renders logs ordered newest-first with metadata columns and pagination controls", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify(makePage([makeEntry()], 0, 75, true)),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify(
            makePage([makeEntry({ event_id: "evt-2", request_id: "req-050" })], 50, 75, false)
          ),
          { status: 200 }
        )
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<LogsClient />);
    await waitFor(() => {
      expect(screen.getByText("req-100")).toBeInTheDocument();
    });
    expect(screen.getByText("Showing 1–1 of 75")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    await waitFor(() => {
      expect(screen.getByText("req-050")).toBeInTheDocument();
    });
    expect(fetchMock.mock.calls[1][0]).toContain("offset=50");
  });

  it("DLOG-02 validates query bounds, omits empty params, and resets offset on filter change", () => {
    const valid = buildLogsQuery({
      ...DEFAULT_LOGS_FILTERS,
      provider: " openai ",
      status: "5xx",
      pii_action: "redacted",
      from: "2026-12-29T00:00:00Z",
      to: "2026-12-30T00:00:00Z",
    });
    expect(valid.ok).toBe(true);
    if (valid.ok) {
      expect(valid.queryString).toBe(
        "limit=50&offset=0&provider=openai&status=5xx&pii_action=redacted&from=2026-12-29T00%3A00%3A00Z&to=2026-12-30T00%3A00%3A00Z"
      );
    }

    const invalid = buildLogsQuery({
      ...DEFAULT_LOGS_FILTERS,
      limit: 201,
      status: "999",
      provider: "x".repeat(129),
      from: "2026-12-30T10:00:00Z",
      to: "2026-12-29T10:00:00Z",
    });
    expect(invalid.ok).toBe(false);
    if (!invalid.ok) {
      expect(invalid.fieldErrors.limit).toBeDefined();
      expect(invalid.fieldErrors.status).toBeDefined();
      expect(invalid.fieldErrors.provider).toBeDefined();
      expect(invalid.fieldErrors.to).toBeDefined();
    }
  });

  it("DLOG-03 opens privacy-safe detail drawer and never renders unexpected raw prompts or PII", async () => {
    const leaky = makeEntry({
      prompt: "SECRET_USER_PROMPT",
      completion: "SECRET_COMPLETION",
      raw_pii: "123.456.789-00",
      api_key: "sk-gw-should-never-appear",
    });
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify(makePage([leaky])), { status: 200 }))
    );

    render(<LogsClient />);
    await waitFor(() => {
      expect(screen.getByText("req-100")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByText("req-100"));
    const dialog = await screen.findByRole("dialog", { name: /request log details/i });
    expect(dialog).toHaveTextContent("CPF, EMAIL");
    expect(dialog).toHaveTextContent("65 ms");
    expect(dialog).not.toHaveTextContent("SECRET_USER_PROMPT");
    expect(dialog).not.toHaveTextContent("SECRET_COMPLETION");
    expect(dialog).not.toHaveTextContent("123.456.789-00");
    expect(dialog).not.toHaveTextContent("sk-gw-should-never-appear");
  });

  it("DLOG-04 shows empty state with Clear filters action and error banner with retry", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ error: { code: "internal_error", message: "db error" } }),
          { status: 500, headers: { "X-Request-Id": "req-log-500" } }
        )
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify(makePage([], 0, 0, false)), { status: 200 })
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<LogsClient />);
    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("db error");
    });
    expect(screen.getByText(/req-log-500/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    await waitFor(() => {
      expect(screen.getByText("No logs match your filters")).toBeInTheDocument();
    });
    expect(screen.getAllByRole("button", { name: /clear filters/i }).length).toBeGreaterThanOrEqual(2);
  });
});
