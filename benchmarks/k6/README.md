# TokenGate k6 Load Benchmark Suite

Reproducible `k6` load test scripts for measuring TokenGate's gateway overhead against the built-in Mock Provider.

## Scripts

- `baseline-chat.js`: Non-streaming `POST /v1/chat/completions` (`stream: false`). Enforces `http_req_duration p(95) < 30ms`, `http_req_failed == 0`, and `checks == 100%`.
- `streaming-sse.js`: Streaming SSE `POST /v1/chat/completions` (`stream: true`). Validates `text/event-stream` and `data: [DONE]`, enforcing `http_req_duration p(95) < 30ms`, `http_req_waiting (TTFB) p(95) < 20ms`, and `http_req_failed == 0`.

## Environment Variables

| Variable | Default | Description |
| --- | --- | --- |
| `BASE_URL` | `http://127.0.0.1:18080` | Target TokenGate HTTP base URL |
| `API_KEY` | `sk-gw-bench-local-key` | Virtual API key (`Bearer` token) |
| `MODEL` | `gpt-4o-mini` | Target model name |
| `VUS` | `8` | Virtual users (increase to `20`–`50` against real Redis) |
| `DURATION` | `15s` | Test duration |

## Mode A — Zero-Docker Local Benchmark (`cmd/benchserver`)

Runs the real TokenGate HTTP stack (`handler.NewMux`, auth, PII guardrail, RPM/TPM rate limiter, atomic budget enforcer, circuit breaker, fallback executor, Mock Provider) backed by in-process `miniredis/v2`:

```bash
# Terminal 1
cd app/backend
go run ./cmd/benchserver

# Terminal 2
k6 run benchmarks/k6/baseline-chat.js
k6 run benchmarks/k6/streaming-sse.js
```

## Mode B — Full Docker Compose Gateway (`cmd/gateway`)

Runs against PostgreSQL + Redis + `cmd/gateway` with `PROVIDER_CHAIN=mock`:

```bash
# 1. Start infra & gateway
docker compose up -d
cd app/backend && PROVIDER_CHAIN=mock LOG_LEVEL=warn go run ./cmd/gateway

# 2. Create a benchmark virtual API key via POST /admin/keys, then run k6:
BASE_URL=http://127.0.0.1:8080 API_KEY=sk-gw-... k6 run benchmarks/k6/baseline-chat.js
BASE_URL=http://127.0.0.1:8080 API_KEY=sk-gw-... k6 run benchmarks/k6/streaming-sse.js
```

## Go In-Process Microbenchmarks

```bash
cd app/backend
go test -bench=BenchmarkChatCompletions -benchmem -run='^$' ./internal/handler
```
