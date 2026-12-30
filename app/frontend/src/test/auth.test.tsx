import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { NextRequest } from "next/server";
import {
  SESSION_COOKIE_NAME,
  getSessionSecretBytes,
  sealSession,
  shouldUseSecureCookie,
  unsealSession,
} from "@/lib/session";
import {
  buildUpstreamHeaders,
  handleLoginRequest,
  handleLogoutRequest,
  proxyAdminRequest,
  resolveAllowedUpstream,
} from "@/lib/proxy";
import { middleware } from "@/middleware";
import { apiFetch } from "@/lib/api-client";
import { AuthBoundary } from "@/components/AuthBoundary";

const TEST_SECRET = new TextEncoder().encode("0123456789abcdef0123456789abcdef-test-secret");

function makeJSONRequest(
  url: string,
  method: string,
  body?: unknown,
  headers: Record<string, string> = {}
): Request {
  const initHeaders: Record<string, string> = {
    "Content-Type": "application/json",
    "X-TokenGate-CSRF": "1",
    Origin: new URL(url).origin,
    ...headers,
  };
  return new Request(url, {
    method,
    headers: initHeaders,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
}

describe("BFF Auth & Session (DAUTH-01..06)", () => {
  it("DAUTH-01 rejects empty ADMIN_API_KEY with 400 without calling gateway", async () => {
    const fetchSpy = vi.fn();
    const req = makeJSONRequest("http://localhost:3000/api/auth/login", "POST", {
      apiKey: "   ",
    });

    const resp = await handleLoginRequest(req, {
      fetchImpl: fetchSpy,
      gatewayBaseUrl: "http://gw.internal",
      sessionSecret: TEST_SECRET,
    });

    expect(resp.status).toBe(400);
    expect(resp.headers.get("set-cookie")).toBeNull();
    expect(resp.headers.get("cache-control")).toContain("no-store");
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it("DAUTH-01 rejects invalid ADMIN_API_KEY when gateway returns 401 without setting cookie", async () => {
    const fetchSpy = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ error: { code: "invalid_admin_key" } }), {
        status: 401,
        headers: { "X-Request-Id": "req-401" },
      })
    );
    const req = makeJSONRequest("http://localhost:3000/api/auth/login", "POST", {
      apiKey: "wrong-admin-key",
    });

    const resp = await handleLoginRequest(req, {
      fetchImpl: fetchSpy,
      gatewayBaseUrl: "http://gw.internal",
      sessionSecret: TEST_SECRET,
    });
    const body = (await resp.json()) as { error?: { message?: string } };

    expect(resp.status).toBe(401);
    expect(resp.headers.get("set-cookie")).toBeNull();
    expect(resp.headers.get("x-request-id")).toBe("req-401");
    expect(body.error?.message).toMatch(/invalid admin api key/i);
  });

  it("DAUTH-01 rejects malformed and oversized login payloads cleanly", async () => {
    const badJsonReq = new Request("http://localhost:3000/api/auth/login", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-TokenGate-CSRF": "1",
        Origin: "http://localhost:3000",
      },
      body: "{bad",
    });
    const badResp = await handleLoginRequest(badJsonReq, { sessionSecret: TEST_SECRET });
    expect(badResp.status).toBe(400);

    const hugeReq = makeJSONRequest("http://localhost:3000/api/auth/login", "POST", {
      apiKey: "x".repeat(5000),
    });
    const hugeResp = await handleLoginRequest(hugeReq, { sessionSecret: TEST_SECRET });
    expect(hugeResp.status).toBe(413);
  });

  it("DAUTH-02 seals verified ADMIN_API_KEY in HttpOnly AES-256-GCM cookie with zero key leakage", async () => {
    const adminKey = "super-secret-admin-key-123456";
    const fetchSpy = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ routes: [] }), {
        status: 200,
        headers: { "X-Request-Id": "req-login-ok" },
      })
    );
    const req = makeJSONRequest("https://console.tokengate.dev/api/auth/login", "POST", {
      apiKey: adminKey,
    });

    const resp = await handleLoginRequest(req, {
      fetchImpl: fetchSpy,
      gatewayBaseUrl: "http://gw.internal",
      sessionSecret: TEST_SECRET,
      nowMs: 1_000_000,
    });
    const text = await resp.text();
    const setCookie = resp.headers.get("set-cookie") ?? "";

    expect(resp.status).toBe(200);
    expect(JSON.parse(text)).toEqual({ authenticated: true });
    expect(text).not.toContain(adminKey);
    expect(setCookie).toContain(`${SESSION_COOKIE_NAME}=`);
    expect(setCookie).toContain("HttpOnly");
    expect(setCookie).toContain("SameSite=Lax");
    expect(setCookie).toContain("Path=/");
    expect(setCookie).toContain("Max-Age=28800");
    expect(setCookie).toContain("Secure");
    expect(setCookie).not.toContain(adminKey);

    const token = setCookie.split(";")[0].split("=")[1];
    const unsealed = await unsealSession(token, 1_000_001, TEST_SECRET);
    expect(unsealed?.apiKey).toBe(adminKey);

    // Tampered token fails verification
    const tampered = `${token.slice(0, -2)}AA`;
    expect(await unsealSession(tampered, 1_000_001, TEST_SECRET)).toBeNull();
    // Expired token fails verification
    expect(await unsealSession(token, 1_000_000 + 28_800_001, TEST_SECRET)).toBeNull();
  });

  it("DAUTH-02 derives 32-byte AES key via SHA-256 for 32-byte and longer secrets and rejects short production secrets", async () => {
    await expect(
      getSessionSecretBytes({ NODE_ENV: "production", SESSION_SECRET: "a".repeat(31) })
    ).rejects.toThrow(/32 bytes/i);

    await expect(
      getSessionSecretBytes({ NODE_ENV: "production" })
    ).rejects.toThrow(/32 bytes/i);

    const key32 = await getSessionSecretBytes({
      NODE_ENV: "production",
      SESSION_SECRET: "a".repeat(32),
    });
    expect(key32.byteLength).toBe(32);

    const key64 = await getSessionSecretBytes({
      NODE_ENV: "production",
      SESSION_SECRET: "b".repeat(64),
    });
    expect(key64.byteLength).toBe(32);

    const sealed = await sealSession("admin-key-long-secret", 5_000, key64);
    const unsealed = await unsealSession(sealed, 6_000, key64);
    expect(unsealed?.apiKey).toBe("admin-key-long-secret");

    expect(
      shouldUseSecureCookie(new Request("http://localhost:3000/api/auth/login"), {
        NODE_ENV: "production",
      })
    ).toBe(false);
    expect(
      shouldUseSecureCookie(new Request("http://[::1]:3000/api/auth/login"), {
        NODE_ENV: "production",
      })
    ).toBe(false);
    expect(
      shouldUseSecureCookie(new Request("https://dashboard.example.com/api/auth/login"), {
        NODE_ENV: "production",
      })
    ).toBe(true);
  });

  it("DAUTH-03 returns 503 on gateway outage/5xx and 502 on unexpected non-200 status without cookie", async () => {
    const req = makeJSONRequest("http://localhost:3000/api/auth/login", "POST", {
      apiKey: "valid-looking-key",
    });

    const netResp = await handleLoginRequest(req.clone(), {
      fetchImpl: vi.fn().mockRejectedValue(new Error("ECONNREFUSED")),
      gatewayBaseUrl: "http://gw.internal",
      sessionSecret: TEST_SECRET,
    });
    expect(netResp.status).toBe(503);
    expect(netResp.headers.get("set-cookie")).toBeNull();
    expect((await netResp.json()).error.message).toMatch(/gateway unavailable/i);

    const resp500 = await handleLoginRequest(req.clone(), {
      fetchImpl: vi.fn().mockResolvedValue(new Response("err", { status: 500 })),
      gatewayBaseUrl: "http://gw.internal",
      sessionSecret: TEST_SECRET,
    });
    expect(resp500.status).toBe(503);
    expect(resp500.headers.get("set-cookie")).toBeNull();

    const resp403 = await handleLoginRequest(req.clone(), {
      fetchImpl: vi.fn().mockResolvedValue(new Response("forbidden", { status: 403 })),
      gatewayBaseUrl: "http://gw.internal",
      sessionSecret: TEST_SECRET,
    });
    expect(resp403.status).toBe(502);
    expect(resp403.headers.get("set-cookie")).toBeNull();
  });

  it("DAUTH-04 redirects unauthenticated page requests to /login and returns 401 on proxy routes", async () => {
    const mwResp = await middleware(new NextRequest("http://localhost:3000/logs"));
    expect(mwResp.status).toBe(307);
    expect(mwResp.headers.get("location")).toBe("http://localhost:3000/login");
    expect(mwResp.headers.get("cache-control")).toContain("no-store");

    const apiResp = await proxyAdminRequest(
      new Request("http://localhost:3000/api/admin/routes", { method: "GET" }),
      ["routes"],
      { sessionSecret: TEST_SECRET }
    );
    expect(apiResp.status).toBe(401);
    expect(apiResp.headers.get("cache-control")).toContain("no-store");
    expect(apiResp.headers.get("set-cookie")).toContain("Max-Age=0");
  });

  it("DAUTH-05 clears session cookie on logout and upstream 401 and invokes unauthorized redirect", async () => {
    const logoutReq = makeJSONRequest("http://localhost:3000/api/auth/logout", "POST", {});
    const logoutResp = await handleLogoutRequest(logoutReq);
    expect(logoutResp.status).toBe(200);
    expect(logoutResp.headers.get("set-cookie")).toContain("Max-Age=0");
    expect(logoutResp.headers.get("cache-control")).toContain("no-store");

    const token = await sealSession("admin-key", 1_000, TEST_SECRET);
    const proxy401 = await proxyAdminRequest(
      new Request("http://localhost:3000/api/admin/routes", {
        method: "GET",
        headers: { Cookie: `${SESSION_COOKIE_NAME}=${token}` },
      }),
      ["routes"],
      {
        fetchImpl: vi.fn().mockResolvedValue(new Response("{}", { status: 401 })),
        gatewayBaseUrl: "http://gw.internal",
        sessionSecret: TEST_SECRET,
        nowMs: 2_000,
      }
    );
    expect(proxy401.status).toBe(401);
    expect(proxy401.headers.get("set-cookie")).toContain("Max-Age=0");

    const redirectSpy = vi.fn();
    function TriggerUnauthorized() {
      return (
        <button
          type="button"
          onClick={() => {
            void apiFetch("/api/admin/routes").catch(() => {});
          }}
        >
          Probe
        </button>
      );
    }

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: { code: "unauthorized", message: "expired" } }), {
          status: 401,
          headers: { "X-Request-Id": "req-exp" },
        })
      )
    );

    render(
      <AuthBoundary redirectImpl={redirectSpy}>
        <TriggerUnauthorized />
      </AuthBoundary>
    );
    fireEvent.click(screen.getByRole("button", { name: "Probe" }));
    await waitFor(() => {
      expect(redirectSpy).toHaveBeenCalledWith("/login");
    });
  });

  it("DAUTH-06 enforces allowlist, rejects dot segments and wrong verbs, blocks CSRF, strips inbound headers, and sanitizes overview", async () => {
    expect(resolveAllowedUpstream("GET", ["metrics", "overview"])).toEqual({
      upstreamPath: "/admin/metrics/overview",
      kind: "overview",
    });
    expect(resolveAllowedUpstream("GET", ["logs"])).toEqual({
      upstreamPath: "/admin/logs",
      kind: "logs",
    });
    expect(resolveAllowedUpstream("GET", ["routes"])).toEqual({
      upstreamPath: "/admin/routes",
      kind: "routes",
    });
    expect(resolveAllowedUpstream("GET", ["keys"])).toEqual({
      upstreamPath: "/admin/keys",
      kind: "keys_list",
    });
    expect(resolveAllowedUpstream("POST", ["keys"])).toEqual({
      upstreamPath: "/admin/keys",
      kind: "keys_create",
    });
    expect(resolveAllowedUpstream("POST", ["keys", "k_123", "revoke"])).toEqual({
      upstreamPath: "/admin/keys/k_123/revoke",
      kind: "keys_revoke",
    });

    // Traversal dot segments rejected with 404
    expect(resolveAllowedUpstream("POST", ["keys", "..", "revoke"])).toEqual({
      errorStatus: 404,
    });
    expect(resolveAllowedUpstream("POST", ["keys", ".", "revoke"])).toEqual({
      errorStatus: 404,
    });
    expect(resolveAllowedUpstream("GET", ["secrets"])).toEqual({ errorStatus: 404 });
    expect(resolveAllowedUpstream("DELETE", ["keys"])).toEqual({ errorStatus: 405 });
    expect(resolveAllowedUpstream("PUT", ["routes"])).toEqual({ errorStatus: 405 });

    // Inbound Cookie and Authorization are never forwarded
    const outbound = buildUpstreamHeaders(
      new Request("http://localhost:3000/api/admin/routes", {
        headers: {
          Cookie: `${SESSION_COOKIE_NAME}=secret-cookie`,
          Authorization: "Bearer spoofed",
          "X-Request-Id": "req-trace-1",
        },
      }),
      "real-admin-key",
      false,
      "fallback-id"
    );
    expect(outbound.get("cookie")).toBeNull();
    expect(outbound.get("authorization")).toBe("Bearer real-admin-key");
    expect(outbound.get("x-request-id")).toBe("req-trace-1");

    const token = await sealSession("real-admin-key", 1_000, TEST_SECRET);

    // Cross-origin CSRF rejected with 403
    const csrfResp = await proxyAdminRequest(
      new Request("http://localhost:3000/api/admin/keys/k1/revoke", {
        method: "POST",
        headers: {
          Cookie: `${SESSION_COOKIE_NAME}=${token}`,
          Origin: "http://localhost:9999",
          "Content-Type": "application/json",
          "X-TokenGate-CSRF": "1",
        },
      }),
      ["keys", "k1", "revoke"],
      { sessionSecret: TEST_SECRET, nowMs: 2_000 }
    );
    expect(csrfResp.status).toBe(403);

    // Oversized POST body rejected with 413
    const bigBodyResp = await proxyAdminRequest(
      new Request("http://localhost:3000/api/admin/keys", {
        method: "POST",
        headers: {
          Cookie: `${SESSION_COOKIE_NAME}=${token}`,
          Origin: "http://localhost:3000",
          "Content-Type": "application/json",
          "X-TokenGate-CSRF": "1",
        },
        body: JSON.stringify({ tenant_id: "t", name: "n", pad: "a".repeat(1_050_000) }),
      }),
      ["keys"],
      { sessionSecret: TEST_SECRET, nowMs: 2_000 }
    );
    expect(bigBodyResp.status).toBe(413);

    // Invalid upstream JSON returns 502 with X-Request-Id
    const badUpstreamResp = await proxyAdminRequest(
      new Request("http://localhost:3000/api/admin/routes", {
        method: "GET",
        headers: { Cookie: `${SESSION_COOKIE_NAME}=${token}` },
      }),
      ["routes"],
      {
        fetchImpl: vi.fn().mockResolvedValue(
          new Response("not-json", { status: 200, headers: { "X-Request-Id": "req-502" } })
        ),
        gatewayBaseUrl: "http://gw.internal",
        sessionSecret: TEST_SECRET,
        nowMs: 2_000,
      }
    );
    expect(badUpstreamResp.status).toBe(502);
    expect(badUpstreamResp.headers.get("x-request-id")).toBe("req-502");

    // Overview response strips unexpected sensitive fields
    const ovwResp = await proxyAdminRequest(
      new Request("http://localhost:3000/api/admin/metrics/overview?window=7d", {
        method: "GET",
        headers: { Cookie: `${SESSION_COOKIE_NAME}=${token}` },
      }),
      ["metrics", "overview"],
      {
        fetchImpl: vi.fn().mockResolvedValue(
          new Response(
            JSON.stringify({
              window: { from: "2026-12-01T00:00:00Z", to: "2026-12-08T00:00:00Z", bucket_interval: "6h" },
              summary: { total_requests: 12, raw_prompt: "SECRET_PII", budget_summary: { billing_month: "2026-12" } },
              breakdowns: { by_provider: [], by_model: [], by_status: [] },
              timeseries: [],
              leaked_secret: "TOP_SECRET",
            }),
            { status: 200, headers: { "X-Request-Id": "req-ovw" } }
          )
        ),
        gatewayBaseUrl: "http://gw.internal",
        sessionSecret: TEST_SECRET,
        nowMs: 2_000,
      }
    );
    const ovwText = await ovwResp.text();
    expect(ovwResp.status).toBe(200);
    expect(ovwResp.headers.get("cache-control")).toContain("no-store");
    expect(ovwText).not.toContain("SECRET_PII");
    expect(ovwText).not.toContain("TOP_SECRET");
    expect(JSON.parse(ovwText).summary.total_requests).toBe(12);
  });
});
