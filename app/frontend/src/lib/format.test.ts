import { test } from "node:test";
import assert from "node:assert/strict";
import {
  buildLogsQueryString,
  formatLatency,
  formatMicroUSD,
  formatRatePct,
  formatUSD,
  usdToMicroUSD,
} from "./format";

test("DASH-02 formats USD, rates, and latency deterministically", () => {
  assert.equal(formatUSD(142.38, 2), "$142.38");
  assert.equal(formatUSD(0.00001), "<$0.0001");
  assert.equal(formatMicroUSD(null), "Unlimited");
  assert.equal(formatMicroUSD(2_500_000), "$2.50");
  assert.equal(formatRatePct(0.025), "2.50%");
  assert.equal(formatLatency(19), "19ms");
  assert.equal(formatLatency(1250), "1.25s");
});

test("KEYS-01 converts USD budget strings to integer microdollars", () => {
  assert.equal(usdToMicroUSD("50"), 50_000_000);
  assert.equal(usdToMicroUSD("12.3456"), 12_345_600);
  assert.equal(usdToMicroUSD(""), null);
  assert.equal(usdToMicroUSD("-5"), null);
  assert.equal(usdToMicroUSD("abc"), null);
});

test("LOGS-01 builds normalized query strings omitting empty filters", () => {
  const qs = buildLogsQueryString({
    limit: 25,
    offset: 50,
    provider: " openai ",
    model: "",
    status: "422",
    pii_action: "blocked",
    request_id: "req_123",
  });
  const params = new URLSearchParams(qs);
  assert.equal(params.get("limit"), "25");
  assert.equal(params.get("offset"), "50");
  assert.equal(params.get("provider"), "openai");
  assert.equal(params.get("status"), "422");
  assert.equal(params.get("pii_action"), "blocked");
  assert.equal(params.get("request_id"), "req_123");
  assert.equal(params.has("model"), false);
});
