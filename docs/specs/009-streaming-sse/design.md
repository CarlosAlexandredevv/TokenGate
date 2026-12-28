# Streaming SSE with Accurate Token Accounting — Design

## Architecture Overview

Streaming extends the existing layered architecture without introducing external dependencies (ADR-0001):

1. **Provider Layer (`internal/provider`)**:
   - `StreamOptions`, `StreamDelta`, `StreamChoice`, `StreamChunk`, `Stream`, and optional `StreamProvider` interface in `provider.go`.
   - Keeping `StreamProvider` as an optional interface preserves backwards compatibility with all existing `Provider` stubs in tests.
   - `Mock.ChatCompletionStream` produces deterministic word-level chunks with configurable `Latency` (TTFT), `ChunkDelay`, `ErrorStatus` (pre-stream), `MidStreamErrorAt` (1-based chunk index), and `OmitStreamUsage`.
   - `OpenAICompatible.ChatCompletionStream` sends `stream: true` + `stream_options: { include_usage: true }`, validates `200 text/event-stream`, and streams parsed `StreamChunk` values via a bounded `bufio.Reader` SSE parser (`maxSSELineBytes = 1 MiB`).

2. **Fallback & Circuit Breaker Layer (`internal/fallback`)**:
   - `Executor.ExecuteStream(ctx, req) (StreamResult, error)` iterates over the provider chain identically to `Execute`.
   - For each provider, `AttemptTimeout` governs connection + receiving the **first chunk** via a `time.AfterFunc` timer that cancels a derived `streamCtx`. Once the first chunk arrives, the timer is stopped so long-running streams are governed only by the parent request `ctx`.
   - Circuit breaker outcome is deferred until the stream finishes via `StreamResult.Finish(outcome StreamOutcome)` (`StreamOutcomeSuccess`, `StreamOutcomeFailure`, `StreamOutcomeCanceled`), which is idempotent (`sync.Once`) and closes the underlying stream and cancels `streamCtx`.
   - If a provider returns `io.EOF` on the very first `Next()` (0 chunks), `ExecuteStream` treats it as `502 invalid_upstream_response`, records a breaker failure, and falls back.

3. **HTTP Handler Layer (`internal/handler/chat.go`)**:
   - Pre-flight pipeline (auth -> decode -> validate -> model scope -> PII -> RPM/TPM -> budget reserve) is shared verbatim between non-streaming and streaming requests.
   - When `req.Stream` is `true`, the handler delegates to `handleStreamingChat`:
     - Calls `exec.ExecuteStream(r.Context(), req)`.
     - Any error from `ExecuteStream` happens before any bytes are written -> refunds TPM & budget, writes standard JSON error envelope.
     - On success, clears the response write deadline with `http.NewResponseController(w).SetWriteDeadline(time.Time{})`, sets SSE + gateway headers, writes HTTP `200`, and streams `FirstChunk` followed by `Next(r.Context())` chunks, flushing after each frame.
     - Tracks accumulated completion text, final `Usage` (if provided by upstream), and resolved `Model`.
     - Handles `io.EOF` (`data: [DONE]\n\n` + `StreamOutcomeSuccess`), client cancel / write error (`StreamOutcomeCanceled`), and mid-stream upstream error (`event: error` SSE frame + `StreamOutcomeFailure`).
     - Always reconciles TPM (`reconcileTPM`) and atomic monthly budget (`reconcileBudget`) with `context.WithoutCancel(r.Context())` using exact upstream usage or deterministic fallback estimation.
     - Emits a single structured log line with `stream=true`, `ttft_ms`, and `usage_source`.
