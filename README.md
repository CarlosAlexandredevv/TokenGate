# TokenGate

> **Status:** Active development (Phase 1 & 2 complete; Phase 3 dashboard & sandbox implemented — remaining: public demo deployment & final walkthrough).

**TokenGate** is a multi-tenant AI Gateway written in Go that sits between client applications and LLM providers (OpenAI, Anthropic, Google Gemini). It provides a single OpenAI-compatible API (`POST /v1/chat/completions`) with built-in resilience, cost governance, PII protection, and asynchronous observability.

---

## Why TokenGate?

Applications calling LLM providers directly face four recurring production problems:

- **Operational fragility:** provider `429`, `5xx`, or latency spikes break user-facing flows.
- **Unbounded cost:** no per-tenant monthly budget cap or visibility into cost per route.
- **Privacy exposure:** prompts may leak sensitive data (PII) to external APIs before sanitization.
- **Fragmented observability:** no centralized tracking for latency (P50/P95), token usage, fallbacks, and errors.

TokenGate centralizes these concerns at the edge with minimal latency overhead.

---

## Planned Architecture

```mermaid
flowchart LR
    Client["Client SDK / App"] -->|"Bearer sk-gw-..."| GW["TokenGate API (Go)"]
    GW -->|"Auth, Rate Limit, Budget (Lua), Circuit Breaker"| Redis["Redis"]
    GW -->|"PII Guardrail (block / redact)"| Adapter["Provider Adapters"]
    Adapter --> OpenAI["OpenAI"]
    Adapter --> Anthropic["Anthropic"]
    Adapter --> Gemini["Google Gemini"]
    Adapter --> Mock["Mock Provider"]
    GW -.->|"Async event (XADD)"| Streams["Redis Streams"]
    Streams --> Worker["Telemetry Worker (Go)"]
    Worker --> PG["PostgreSQL"]
    GW -->|"Config / Keys / Routes"| PG
    Web["Next.js Dashboard & Sandbox"] --> GW
    Web --> PG
    GW -.->|"Traces & Metrics"| OTel["OpenTelemetry"]
```

---

## Core Capabilities

- **Multi-tenant virtual keys:** `sk-gw-<random>` keys stored as secure hashes (shown once at creation), scoped to allowed models/routes, RPM/TPM limits, monthly USD budget, and status (`active` / `revoked`). Provider API keys never leave the gateway.
- **Unified OpenAI-compatible contract:** `POST /v1/chat/completions` supporting both JSON and Server-Sent Events (`text/event-stream`) with accurate input/output token accounting, plus a configurable Mock Provider (latency, `429`/`500` injection, timeouts) for tests, benchmarks, and sandbox demos.
- **Routing, fallback & distributed circuit breaker:** ordered provider/model chains per route with automatic fallback on timeouts, network errors, `429`, and `5xx` (never on client `4xx`). Circuit breaker state (`CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED`) is shared in Redis. Responses include `X-Gateway-Provider`, `X-Gateway-Model`, `X-Gateway-Fallback-Count`, and `X-Request-Id`.
- **Rate limiting & atomic budget enforcement:** per-API-key RPM/TPM limits in Redis (Lua, fail-open), soft-limit alert at 80% of monthly spend (once per billing cycle), and hard-limit blocking at 100% (`402 Payment Required` with `budget_exceeded`). Monthly spend uses integer microdollars in Redis Lua (fail-closed `503 budget_unavailable` on Redis outage) reconciled and rehydrated against PostgreSQL.
- **Pre-flight PII guardrail:** detects CPF, CNPJ, email, phone numbers, and credit card numbers (with mod-11/Luhn validation) across all chat message roles before rate limiting, budgeting, or forwarding to providers. Per-key policy (`pii_policy` with `DEFAULT_PII_POLICY` fallback): `off`, `block` (`422 Unprocessable Entity` with `pii_detected`), or one-way `redact` (`[CPF_1]`, `[EMAIL_1]`, etc.). Responses emit `X-Gateway-PII-Action` and `X-Gateway-PII-Count`; logs never store raw PII.
- **Asynchronous telemetry & auditing:** cost calculated from a versioned per-model pricing table. Detailed request logs are published to **Redis Streams** off the hot path and persisted to PostgreSQL by a dedicated Go worker.
- **Observability & dashboard:** structured logs with `request_id`, OpenTelemetry traces/metrics, and a Next.js dashboard with metrics (requests, spend vs. budget, error/fallback rates, P50/P95 latency), searchable trace logs, key/route management, and a public Mock Sandbox.

---

## Key Technical Decisions

Formal decision records will live in `docs/adr/` as the architecture evolves. Starting choices:

| Decision | Choice | Rationale |
| --- | --- | --- |
| Core language | Go (`stdlib`-first) | Low latency, low memory footprint, strong concurrency primitives, and minimal external dependencies (`net/http`, `context`, `log/slog`, `testing`). |
| Async telemetry queue | Redis Streams in Go | Reuses Redis already required for rate limiting and circuit breaking; avoids running a separate Node.js runtime (e.g., BullMQ). |
| Atomic budget tracking | Redis Lua scripts + PostgreSQL reconciliation | Prevents concurrent requests from overshooting a tenant's monthly cap without holding DB row locks on the hot path. |
| Development workflow | Spec-Driven Development (`docs/specs/`) + PR-based delivery | Every feature starts with a concise specification and acceptance criteria before implementation. |
| Repository layout | Symmetric monorepo (`app/backend/` + `app/frontend/`) | Clear boundary between the Go gateway/worker and Next.js dashboard with shared specs, ADRs, and Docker Compose (see [`docs/adr/0003-monorepo-backend-frontend-layout.md`](docs/adr/0003-monorepo-backend-frontend-layout.md)). |

---

## Repository Structure

```text
TokenGate/
|-- app/
|   |-- backend/
|   |   |-- go.mod
|   |   |-- cmd/
|   |   |   |-- benchserver/# Benchmark harness server (k6)
|   |   |   |-- gateway/    # HTTP proxy entrypoint
|   |   |   `-- worker/     # Async Redis Streams telemetry worker
|   |   `-- internal/
|   |       |-- analytics/  # Observability metrics & privacy-safe log queries
|   |       |-- apikey/     # Virtual API key generation, hashing, and PG store
|   |       |-- breaker/    # Redis-backed distributed circuit breaker
|   |       |-- budget/     # Atomic monthly micro-USD budget, pricing cache, PG usage
|   |       |-- config/     # Environment & runtime configuration
|   |       |-- fallback/   # Ordered provider fallback executor
|   |       |-- handler/    # HTTP handlers, CORS, sandbox & governance middleware
|   |       |-- observability/ # OpenTelemetry traces & metrics setup
|   |       |-- pii/        # Pre-flight PII guardrail (CPF, CNPJ, card, email, phone)
|   |       |-- provider/   # OpenAI-compatible & Mock Provider adapters
|   |       |-- ratelimit/  # Redis Lua per-key RPM/TPM rate limiter
|   |       |-- store/      # PostgreSQL pool & embedded SQL migrations
|   |       `-- telemetry/  # Async Redis Streams producer & consumer
|   `-- frontend/           # Next.js observability dashboard & interactive sandbox
|-- docs/
|   |-- specs/              # Feature specs (SDD)
|   `-- adr/                # Architecture Decision Records
`-- docker-compose.yml      # Local PostgreSQL & Redis stack
```

---

## Roadmap

### Phase 1 - Core Proxy
- [x] Local infrastructure (`docker-compose.yml` with PostgreSQL and Redis) & config loader
- [x] Virtual API keys (hashing, scopes, revocation)
- [x] `POST /v1/chat/completions` + Mock Provider
- [x] First real provider adapter
- [x] Fallback chains & Redis-backed circuit breaker
- [x] Resilience tests (`CLOSED` -> `OPEN` -> `HALF-OPEN` -> `CLOSED`, fallback behavior)

### Phase 2 - Governance & Telemetry
- [x] RPM/TPM rate limiting & atomic monthly budget enforcement (Lua)
- [x] Pre-flight PII guardrail (`off`, `block`, `redact`)
- [x] Streaming SSE with accurate token accounting
- [x] Async telemetry pipeline (Redis Streams + Go worker + PostgreSQL)
- [x] OpenTelemetry instrumentation (traces & metrics via OTLP HTTP/gRPC and stdout)
- [x] k6 load benchmark
- [x] Concurrency & PII unit/integration tests

### Phase 3 - Product & Showcase
- [x] Next.js observability & management dashboard
- [x] Interactive public Sandbox mode
- [ ] Public demo deployment
- [ ] Final benchmark results and architecture walkthrough

### Future / Optional
- [ ] Semantic caching with PostgreSQL + `pgvector` (`X-Cache: HIT`, `$0` cost at cosine similarity `>= 0.95`)
- [ ] Infrastructure as Code (AWS via Terraform or CDK)

---

## Benchmarks

Target: **< 30 ms P95 gateway overhead** measured against the built-in Mock Provider with `k6`.

| Metric | Target | Measured (`k6` non-streaming) | Measured (`k6` SSE streaming) |
| --- | --- | --- | --- |
| Gateway overhead (P95) | `< 30 ms` | **19.90 ms** (P50: 10.07 ms, avg: 10.92 ms) | **17.66 ms** (P50: 9.33 ms, TTFB P95: 10.46 ms) |
| Throughput (8 VUs, 15s) | — | **721.91 req/s** (10,833 reqs) | **788.28 req/s** (11,830 reqs) |
| Error rate (mock baseline) | `0%` | **0.00%** (0 / 10,833) | **0.00%** (0 / 11,830) |

> **Conditions:** Measured on Linux x86_64 (8 vCPU, Intel Xeon, Go `1.27.3`, `k6 v2.4.0`) against `cmd/benchserver` running the full `handler.NewMux` governance pipeline (virtual key auth, PII `redact`, RPM/TPM Lua rate limiter, atomic monthly budget Lua enforcer, Redis circuit breaker, fallback executor, Mock Provider at `0 ms` latency) backed by in-process `miniredis/v2`. See [`benchmarks/k6/README.md`](./benchmarks/k6/README.md) to reproduce locally or against Docker Compose Redis + PostgreSQL.

---

## Getting Started

**Prerequisites:** Go `1.27+` and Docker (for local PostgreSQL and Redis)

```bash
# Start PostgreSQL and Redis
docker compose up -d

# Copy and fill required environment variables (DATABASE_URL, REDIS_URL, ADMIN_API_KEY)
cp .env.example .env

# Run the gateway (embedded SQL migrations run automatically at startup)
cd app/backend
go run ./cmd/gateway
```

---

## Contributing & Workflow

Development follows a spec-first, PR-based workflow:

1. Write a short feature spec under `docs/specs/` (contract, edge cases, acceptance criteria).
2. Document significant architectural choices as an ADR under `docs/adr/`.
3. Implement on a feature branch with tests covering the spec.
4. Open a pull request against `main`.

---

## License

MIT - _to be added._
