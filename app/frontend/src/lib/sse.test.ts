import { test } from "node:test";
import assert from "node:assert/strict";
import { parseSSEBuffer } from "./sse";

test("SBOX-03 parses split SSE frames and detects [DONE]", () => {
  const chunk1 = 'data: {"choices":[{"delta":{"content":"Hel"}}]}\n\ndata: {"cho';
  const r1 = parseSSEBuffer(chunk1);
  assert.equal(r1.frame.textDelta, "Hel");
  assert.equal(r1.frame.done, false);
  assert.equal(r1.remaining, 'data: {"cho');

  const chunk2 = r1.remaining + 'ices":[{"delta":{"content":"lo!"}}]}\n\ndata: [DONE]\n\n';
  const r2 = parseSSEBuffer(chunk2);
  assert.equal(r2.frame.textDelta, "lo!");
  assert.equal(r2.frame.done, true);
  assert.equal(r2.remaining, "");
});

test("SBOX-03 handles malformed JSON and error events safely", () => {
  const bad =
    'data: {not-json}\n\nevent: error\ndata: {"error":{"code":"upstream_stream_error","message":"boom"}}\n\n';
  const res = parseSSEBuffer(bad);
  assert.equal(res.frame.textDelta, "");
  assert.equal(res.frame.errorMessage, "boom");
  assert.equal(res.frame.done, false);
});
