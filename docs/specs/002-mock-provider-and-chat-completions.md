# 002 - Mock Provider and POST /v1/chat/completions

- **Status:** Implemented
- **Phase:** Phase 1
- **Related ADR(s):** [0001](../adr/0001-go-stdlib-first.md), [0003](../adr/0003-monorepo-backend-frontend-layout.md)

## Goal

Define the core `provider.Provider` contract, add a configurable in-memory Mock Provider (latency, error injection, and context cancellation), and expose a non-streaming OpenAI-compatible `POST /v1/chat/completions` endpoint with gateway traceability headers (`X-Request-Id`, `X-Gateway-Provider`, `X-Gateway-Model`, `X-Gateway-Fallback-Count`). This establishes the proxy boundary for tests, benchmarks, and upcoming real provider adapters using only the Go standard library.

## Non-Goals

- Virtual API key authentication (`Authorization: Bearer sk-gw-...`) — covered in a separate Phase 1 spec.
- Real upstream providers (OpenAI, Anthropic, Google Gemini).
- Fallback chains and Redis-backed circuit breaker (`X-Gateway-Fallback-Count` is always `0` in this slice).
- Streaming SSE responses (`stream: true`) — planned for Phase 2.
- Rate limiting, budget enforcement, PII redaction/blocking, PostgreSQL persistence, or Redis Streams telemetry.
- Persisting or logging raw prompt/message contents.

## Contract / Interface

### 1. Provider Interface & Shared Types (`app/backend/internal/provider`)

```go
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream,omitempty"`
}

type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type ChatResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

type Provider interface {
	Name() string
	ChatCompletion(ctx context.Context, req ChatRequest) (ChatResponse, error)
}
```

Upstream failures are returned as `*provider.Error` (implementing `error`):

```go
type Error struct {
	StatusCode int
	Type       string
	Code       string
	Message    string
}
```

Preserving `StatusCode` keeps non-retryable client `4xx` errors strictly distinguishable from retryable `429` and `5xx` errors for future fallback chains (client `4xx` errors must never trigger provider fallbacks).

### 2. Mock Provider (`app/backend/internal/provider/mock.go`)

- `MockConfig`:
  - `Latency time.Duration`: simulated processing delay before responding (respects `ctx.Done()`).
  - `ErrorStatus int`: when `> 0` (`400`–`599`), returns `*provider.Error` with that HTTP status.
  - `ResponseText string`: optional fixed assistant content; when empty, defaults to `"Mock response from model " + req.Model`.
- `Name()` returns `"mock"`.
- Concurrency: safe for concurrent calls (configuration is immutable after construction).
- Delay uses `time.NewTimer` with `defer timer.Stop()` and selects against `ctx.Done()` so cancelled requests do not leak timers.
- Response fields:
  - `ID`: `"chatcmpl-"` + 16 random bytes hex-encoded via `crypto/rand`.
  - `Object`: `"chat.completion"`.
  - `Created`: `time.Now().Unix()`.
  - `Model`: `req.Model`.
  - `Choices`: single choice with `Index: 0`, `Message.Role: "assistant"`, `FinishReason: "stop"`.
  - `Usage`: deterministic zero-dependency token estimate (`0` if trimmed text is empty, otherwise `(len(trimmed)+3)/4`), summed over message contents for `prompt_tokens`, computed on assistant content for `completion_tokens`, and `total_tokens = prompt_tokens + completion_tokens`.

### 3. Configuration (`.env.example` and `app/backend/internal/config`)

All new variables are optional so existing Phase 1 setups keep working unchanged:

| Variable | Required | Default | Validation |
| --- | --- | --- | --- |
| `MOCK_LATENCY` | No | `0s` | Valid non-negative Go duration (`time.ParseDuration`, `>= 0`) |
| `MOCK_ERROR_STATUS` | No | `0` | `0` (disabled) or integer HTTP error status between `400` and `599` |
| `MOCK_RESPONSE_TEXT` | No | `""` | Optional string; empty uses the default deterministic reply |

### 4. HTTP Endpoint (`app/backend/internal/handler`)

- `handler.NewMux(p provider.Provider) *http.ServeMux` receives the provider via dependency injection (`cmd/gateway/main.go` wires `provider.NewMock(...)`).
- Route: `POST /v1/chat/completions`.
- Request body limit: `1 MiB` (`1 << 20` bytes) via `http.MaxBytesReader`.
- Request payload validation:
  - Valid single JSON object (reject trailing data after the first JSON value).
  - `model`: required, non-empty after trimming whitespace.
  - `messages`: required, at least one item.
  - Each message: `role` must be one of `system`, `user`, `assistant`; `content` must be non-empty after trimming whitespace.
  - `stream`: must be `false` (or omitted).
- `X-Request-Id` header handling:
  - Reuse incoming header only if trimmed length is `1..128` and contains only `[a-zA-Z0-9._-]`.
  - Otherwise generate a 32-char lowercase hex ID with `crypto/rand`.
- Success response (`200 OK`):
  - Headers:
    - `Content-Type: application/json`
    - `X-Request-Id: <id>`
    - `X-Gateway-Provider: <provider.Name()>`
    - `X-Gateway-Model: <req.Model>`
    - `X-Gateway-Fallback-Count: 0`
  - Body: `provider.ChatResponse` JSON.
- Error response envelope (OpenAI-compatible):
  ```json
  {
    "error": {
      "message": "human-readable description",
      "type": "invalid_request_error",
      "code": "invalid_request"
    }
  }
  ```
  - Always includes `Content-Type: application/json` and `X-Request-Id`.
  - Provider errors also include `X-Gateway-Provider`, `X-Gateway-Model`, and `X-Gateway-Fallback-Count: 0`.
- Structured logging (`log/slog`):
  - Log request metadata only: `request_id`, `provider`, `model`, `status`, `latency_ms`, `prompt_tokens`, `completion_tokens`, `fallback_count` (and error `code`/`type` when applicable).
  - Never log `messages`, `content`, or any raw PII.

## Edge Cases & Error Handling

- Unsupported HTTP method on `/v1/chat/completions` (e.g., `GET`) -> `405 Method Not Allowed` (native `ServeMux` behavior).
- Request body larger than `1 MiB` -> `413 Request Entity Too Large` (`errors.As(err, &maxBytesErr)`).
- Malformed JSON, wrong field types, or trailing garbage -> `400 Bad Request` (`type: "invalid_request_error"`).
- Blank `model`, empty `messages`, invalid `role`, blank `content`, or `stream: true` -> `400 Bad Request`.
- Mock Provider configured with `ErrorStatus` (e.g., `400`, `429`, `500`, `503`) -> returns that exact HTTP status with the OpenAI error envelope.
- `context.DeadlineExceeded` from provider -> `504 Gateway Timeout` (`type: "timeout_error"`, `code: "upstream_timeout"`).
- Client disconnects mid-request (`context.Canceled`) -> mock timer stops immediately via `ctx.Done()`, no leaked goroutine/timer, and no extra response write after cancellation.
- `MOCK_LATENCY` exceeding server `WriteTimeout` (`15s`) -> noted as operational constraint; clients time out cleanly rather than hanging indefinitely.
- Invalid `MOCK_LATENCY` (non-duration or negative) or invalid `MOCK_ERROR_STATUS` (non-integer, `< 400` and `!= 0`, or `> 599`) -> `config.LoadFrom` returns a descriptive error and the gateway exits non-zero.
- Empty or unsafe `X-Request-Id` header -> replaced with a freshly generated random hex ID (prevents header/log injection).

## Acceptance Criteria

- [x] `app/backend/internal/provider` defines `Provider`, `Message`, `ChatRequest`, `ChatResponse`, `Choice`, `Usage`, and `*Error`.
- [x] `provider.Mock` supports `Latency`, `ErrorStatus`, `ResponseText`, deterministic token estimation, random `chatcmpl-...` IDs, and `context.Context` cancellation without timer leaks.
- [x] `config.LoadFrom` validates optional `MOCK_LATENCY`, `MOCK_ERROR_STATUS`, and `MOCK_RESPONSE_TEXT`; `.env.example` documents them with sanitized defaults.
- [x] `handler.NewMux(p provider.Provider)` wires `GET /healthz` and `POST /v1/chat/completions`; `cmd/gateway/main.go` instantiates `provider.NewMock` from config.
- [x] `POST /v1/chat/completions` returns `200 OK` with OpenAI-compatible JSON and headers `X-Request-Id`, `X-Gateway-Provider`, `X-Gateway-Model`, and `X-Gateway-Fallback-Count: 0`.
- [x] Request validation rejects oversized bodies (`413`), malformed/trailing JSON (`400`), invalid/empty `model` or `messages` (`400`), invalid `role` (`400`), blank `content` (`400`), and `stream: true` (`400`).
- [x] `GET /v1/chat/completions` returns `405 Method Not Allowed`.
- [x] Mock error injection (`400`, `429`, `500`) propagates the exact status code in an OpenAI error envelope with `X-Request-Id` and `X-Gateway-*` headers.
- [x] Provider `context.DeadlineExceeded` maps to `504 Gateway Timeout`.
- [x] `X-Request-Id` reuses valid incoming IDs and replaces missing/invalid ones with a random hex ID.
- [x] Structured logs record metadata only (no `messages`, `content`, or raw PII).
- [x] Automated tests cover all criteria above (including concurrent mock calls and context cancellation) and pass `gofmt -l .`, `go vet ./...`, `go test ./...`, and `go build ./...` inside `app/backend/` (`go test -race ./...` requires CGO/gcc on Windows; verified in CI on Linux).
