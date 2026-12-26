# 005-openai-compatible-provider verification

verified_sha: 02e4674470a5677cef2ae495cf4b402339ffdbb3
fix_pass_sha: 5cf66fe32694fda4a8f0f6c843bffc04ce5904a2
**Verdict**: PASS
**Proofs**: `proofs.md` at 02e4674
**Verifier**: independent sub-agent (author != verifier)

## Findings

| Finding | Probe | Fix | Closed |
| --- | --- | --- | --- |
| `OpenAICompatible.ChatCompletion` omits `"stream": false` from the outgoing JSON payload because it marshals `provider.ChatRequest` whose `Stream` field has `json:"stream,omitempty"` (`app/backend/internal/provider/provider.go:18`, `app/backend/internal/provider/openai.go:135-139`), violating `OAI-01` and `## External behavior` | Called `ChatCompletion` against `httptest.NewServer` and inspected raw body: `rawBody={"model":"m","messages":[{"role":"user","content":"hi"}]} hasStream=false val=<nil>` (test `OAI-01` masked this by accepting `"false or omitted"`) | Marshal a local request struct in `openai.go` with `Stream bool` tagged `json:"stream"` (no `omitempty`) so `"stream": false` is always emitted; tighten `OAI-01` test to assert key presence and value `false` | 5cf66fe |

## Notes

- **OAI-11 UTF-8 byte truncation**: `clientErrorFromBody` slices `m[:maxErrorMessageBytes]` (`256` bytes), matching the spec wording literally, but can split a multi-byte UTF-8 rune. Probe with 255 `'a'` bytes + `'é'` (257 bytes) produced `len=256 validUTF8=false lastByte=0xc3` (`encoding/json` replaces invalid bytes with `\ufffd` on response write). Consider backing up to a rune boundary.
- **Unbounded `error.type` and `error.code` on `4xx`/`429`**: `clientErrorFromBody` and the `429` branch pass through `env.Error.Type` and `env.Error.Code` without length caps, and `handler/chat.go` logs both fields via `slog`. Probe with 5000-byte `type`/`code` echoed `len(Type)=5000 len(Code)=5000` on `400` and `len(Code)=5000` on `429`. Consider capping/sanitizing both fields (e.g. matching safe identifier length).
- **Numeric `error.code` on `4xx`**: Because `upstreamErrorEnvelope.Error.Code` is typed as `string`, proxies returning numeric codes (e.g. `{"error":{"message":"model missing","code":400}}`) fail `json.Unmarshal` and fall back to the generic message `"upstream provider error (status 400)"` (safe, no leak).
- **`OAI-07` case-folded secret echo**: Secret filtering uses case-sensitive `strings.Contains(..., o.apiKey)`. Probe with a JSON-escaped key (`\u0073...`) was properly redacted, while a lowercased copy passed through (`"bad sk-secretkey-abcd1234"`). Real OpenAI keys are case-sensitive, so this is unlikely in practice, though `strings.Contains(strings.ToLower(...), strings.ToLower(o.apiKey))` would harden it.
- **`NormalizeOpenAIBaseURL` edges**: Bare trailing `#` (`https://api.openai.com/v1#`) is parsed by Go's `url.Parse` with `u.Fragment == ""` and normalized cleanly to `https://api.openai.com/v1`. `http://:8080/v1` is accepted because `u.Host` is non-empty (`":8080"`). Userinfo (`https://@host`, `https://:pass@host`), bare `?`, `?a=1`, uppercase scheme, and trailing slashes all behaved properly.
- **Verified OK via probes**: Exact `4 MiB` (`4194304`) `200` JSON body succeeded while `4 MiB + 1` (`4194305`) returned `502 invalid_upstream_response`; unexpected `2xx` (`201`, `202`, `204`) returned `502 invalid_upstream_response`; all `3xx` statuses (`300`, `301`, `302`, `303`, `307`, `308`) returned `502 upstream_redirect` with `targetHit=false`.
- **Verified OK via code trace**: `401`/`403` map to `502 upstream_auth_error` (triggers fallback and CB failure); `429` maps to `429 rate_limit_error` (triggers fallback and CB failure); all other `400`–`499` preserve exact `StatusCode` (stops fallback, no CB failure in `fallback/executor.go`); `5xx` drops body verbatim; `ctx.Err()` is wrapped on pre-cancel, `Do`, and `ReadAll` errors; `buildProviders` preserves `FALLBACK_CHAIN` order and `OBS-01` logging excludes secrets, prompts, completions, and raw upstream bodies.
