import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  EMPTY_CREATE_KEY_FORM,
  parseUSDToMicroUSD,
  validateCreateKeyInput,
} from "@/lib/keys";
import { KeysClient } from "@/components/KeysClient";
import type { APIKeyRecord } from "@/lib/types";

function makeKey(overrides: Record<string, unknown> = {}): APIKeyRecord {
  return {
    id: "key-1",
    tenant_id: "tenant-acme",
    name: "Prod Gateway",
    key_prefix: "sk-gw-abc123",
    allowed_models: ["gpt-4o-mini"],
    rpm_limit: 60,
    tpm_limit: 100000,
    monthly_budget_micro_usd: 25_000_000,
    pii_policy: "redact",
    status: "active",
    created_at: "2026-12-29T10:00:00Z",
    revoked_at: null,
    expires_at: null,
    ...overrides,
  } as APIKeyRecord;
}

describe("Virtual API Keys (DKEY-01..05)", () => {
  it("DKEY-01 lists key metadata, filters by tenant_id, and never displays key_hash", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            data: [makeKey({ key_hash: "SHOULD_NEVER_RENDER_HASH" })],
          }),
          { status: 200 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            data: [makeKey({ id: "key-2", tenant_id: "tenant-beta", name: "Beta App" })],
          }),
          { status: 200 }
        )
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<KeysClient />);
    await waitFor(() => {
      expect(screen.getByText("Prod Gateway")).toBeInTheDocument();
    });
    expect(screen.getByText("sk-gw-abc123")).toBeInTheDocument();
    expect(screen.getByText("$25.00")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("SHOULD_NEVER_RENDER_HASH");

    fireEvent.change(screen.getByLabelText("Filter by Tenant ID"), {
      target: { value: "tenant-beta" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));

    await waitFor(() => {
      expect(screen.getByText("Beta App")).toBeInTheDocument();
    });
    expect(fetchMock.mock.calls[1][0]).toBe("/api/admin/keys?tenant_id=tenant-beta");
  });

  it("DKEY-02 validates create form fields and converts USD to exact integer micro-USD", () => {
    expect(parseUSDToMicroUSD("19.99")).toEqual({ ok: true, value: 19_990_000 });
    expect(parseUSDToMicroUSD("0.000001")).toEqual({ ok: true, value: 1 });
    expect(parseUSDToMicroUSD("0")).toMatchObject({ ok: false });
    expect(parseUSDToMicroUSD("1.1234567")).toMatchObject({ ok: false });

    const invalid = validateCreateKeyInput(
      {
        ...EMPTY_CREATE_KEY_FORM,
        tenant_id: " ",
        name: "",
        rpm_limit: "0",
        tpm_limit: "abc",
        monthly_budget_usd: "-5",
        pii_policy: "invalid",
        expires_at: "2020-01-01T00:00:00Z",
      },
      Date.parse("2026-12-30T00:00:00Z")
    );
    expect(invalid.ok).toBe(false);
    if (!invalid.ok) {
      expect(invalid.fieldErrors.tenant_id).toBeDefined();
      expect(invalid.fieldErrors.name).toBeDefined();
      expect(invalid.fieldErrors.rpm_limit).toBeDefined();
      expect(invalid.fieldErrors.tpm_limit).toBeDefined();
      expect(invalid.fieldErrors.monthly_budget_usd).toBeDefined();
      expect(invalid.fieldErrors.pii_policy).toBeDefined();
      expect(invalid.fieldErrors.expires_at).toBeDefined();
    }

    const valid = validateCreateKeyInput(
      {
        tenant_id: "acme",
        name: "CLI",
        allowed_models: "gpt-4o-mini, gpt-4o-mini\nclaude-3-5-haiku",
        rpm_limit: "120",
        tpm_limit: "50000",
        monthly_budget_usd: "19.99",
        pii_policy: "block",
        expires_at: "2027-06-01T00:00:00Z",
      },
      Date.parse("2026-12-30T00:00:00Z")
    );
    expect(valid.ok).toBe(true);
    if (valid.ok) {
      expect(valid.payload).toEqual({
        tenant_id: "acme",
        name: "CLI",
        allowed_models: ["gpt-4o-mini", "claude-3-5-haiku"],
        rpm_limit: 120,
        tpm_limit: 50000,
        monthly_budget_micro_usd: 19_990_000,
        pii_policy: "block",
        expires_at: "2027-06-01T00:00:00Z",
      });
    }
  });

  it("DKEY-03 shows created sk-gw plaintext key once in modal, supports copy, and wipes it on close", async () => {
    const plaintext = "sk-gw-PLAINTEXT-ONCE-ONLY-XYZ";
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ data: [] }), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ...makeKey({ id: "key-new", name: "Once Key" }), api_key: plaintext }),
          { status: 201 }
        )
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ data: [makeKey({ id: "key-new", name: "Once Key" })] }),
          { status: 200 }
        )
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<KeysClient />);
    await waitFor(() => {
      expect(screen.getByText("No virtual API keys found")).toBeInTheDocument();
    });

    fireEvent.click(screen.getAllByRole("button", { name: /create api key/i })[0]);
    fireEvent.change(screen.getByLabelText(/tenant id \*/i), { target: { value: "tenant-acme" } });
    fireEvent.change(screen.getByLabelText(/key name \*/i), { target: { value: "Once Key" } });
    const modal = screen.getByRole("dialog", { name: /create api key/i });
    fireEvent.click(modal.querySelector('button[type="submit"]')!);

    await waitFor(() => {
      expect(screen.getByTestId("onetime-api-key-value")).toHaveTextContent(plaintext);
    });
    expect(screen.getByText(/you will not be able to view this key again/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /copy key/i }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith(plaintext);
    });

    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("onetime-api-key-value")).not.toBeInTheDocument();
    });
    expect(document.body.textContent).not.toContain(plaintext);
  });

  it("DKEY-04 requires explicit confirmation dialog before revoking an active key and hides action on revoked keys", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ data: [makeKey()] }), { status: 200 })
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify(
            makeKey({ status: "revoked", revoked_at: "2026-12-30T15:00:00Z" })
          ),
          { status: 200 }
        )
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<KeysClient />);
    await waitFor(() => {
      expect(screen.getByText("Prod Gateway")).toBeInTheDocument();
    });

    // Clicking Revoke opens dialog without calling API
    fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
    expect(screen.getByRole("dialog", { name: /revoke api key/i })).toHaveTextContent(
      "sk-gw-abc123"
    );
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Canceling does not call revoke
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Confirming calls revoke and updates row
    fireEvent.click(screen.getByRole("button", { name: "Revoke" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm revoke" }));

    await waitFor(() => {
      expect(screen.getByText("revoked")).toBeInTheDocument();
    });
    expect(fetchMock.mock.calls[1][0]).toBe("/api/admin/keys/key-1/revoke");
    expect(screen.queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
  });

  it("DKEY-05 keeps create form inputs on API error and shows error message with X-Request-Id", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ data: [] }), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ error: { message: "api key storage is unavailable" } }),
          { status: 503, headers: { "X-Request-Id": "req-key-503" } }
        )
      );
    vi.stubGlobal("fetch", fetchMock);

    render(<KeysClient />);
    await waitFor(() => {
      expect(screen.getByText("No virtual API keys found")).toBeInTheDocument();
    });

    fireEvent.click(screen.getAllByRole("button", { name: /create api key/i })[0]);
    const tenantInput = screen.getByLabelText(/tenant id \*/i);
    const nameInput = screen.getByLabelText(/key name \*/i);
    fireEvent.change(tenantInput, { target: { value: "tenant-keep" } });
    fireEvent.change(nameInput, { target: { value: "Keep Name" } });
    const modal = screen.getByRole("dialog", { name: /create api key/i });
    fireEvent.click(modal.querySelector('button[type="submit"]')!);

    await waitFor(() => {
      expect(screen.getByRole("alert")).toHaveTextContent("api key storage is unavailable");
    });
    expect(screen.getByText(/req-key-503/)).toBeInTheDocument();
    expect(tenantInput).toHaveValue("tenant-keep");
    expect(nameInput).toHaveValue("Keep Name");
  });
});
