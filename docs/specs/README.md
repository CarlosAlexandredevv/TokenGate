# Feature Specifications (SDD)

Every feature in **TokenGate** starts with a short, verifiable specification before implementation begins.

## Naming & Lifecycle

- Single source of truth: **`docs/specs/`** (alongside `docs/adr/` for Architecture Decision Records).
- Feature format (from `003` onward, managed by `tlc-spec-driven`): `docs/specs/NNN-short-name/` containing `spec.md` and, when complexity warrants, `design.md`, `review.md`, `tasks.md`, `proofs.md`, `verification.md`.
- Legacy specs `001`–`002` remain as single files (`docs/specs/NNN-short-name.md`).
- Shared project spec state lives in [`STATE.md`](./STATE.md) (`## Decisions` and `## Testing`).
- Keep specs focused on **one PR-sized feature**: contract, invariants, edge cases, and testable acceptance criteria.
- Status values: `Draft` -> `Approved` -> `Implemented` (or `Superseded`).

## Index

| ID | Title | Status |
| --- | --- | --- |
| [001](./001-local-config-and-health.md) | Local Infra, Config Loader, and Health Endpoint | Implemented |
| [002](./002-mock-provider-and-chat-completions.md) | Mock Provider and POST /v1/chat/completions | Implemented |
| [003](./003-fallback-and-circuit-breaker/spec.md) | Fallback Chains and Redis-Backed Circuit Breaker | Implemented |
| [004](./004-virtual-api-keys/spec.md) | Virtual API Keys (Hashing, Scoping, Revocation) | Implemented |
| [005](./005-openai-compatible-provider/spec.md) | OpenAI-Compatible Provider Adapter | Implemented |
| [006](./006-rate-limiting/spec.md) | Per-Key RPM/TPM Rate Limiting | Implemented |
| [007](./007-atomic-budget/spec.md) | Atomic Monthly Budget Enforcement | Implemented |
| [008](./008-pii-guardrail/spec.md) | Pre-Flight PII Guardrail | Implemented |
| [009](./009-streaming-sse/spec.md) | Streaming SSE with Accurate Token Accounting | Implemented |
| [010](./010-async-telemetry-pipeline/spec.md) | Async Telemetry Pipeline (Redis Streams + Go Worker + PostgreSQL) | Implemented |
| [011](./011-opentelemetry-instrumentation/spec.md) | OpenTelemetry Instrumentation (Traces & Metrics) | Implemented |
| [012](./012-k6-benchmark-and-concurrency-tests/spec.md) | k6 Load Benchmark Suite & Concurrency/PII Integration Tests | Implemented |
| [013](./013-admin-observability-and-sandbox-api/spec.md) | Admin Observability & Sandbox API | Implemented |
| [014](./014-observability-dashboard/spec.md) | Observability & Management Dashboard (Next.js) | Implemented |
| [015](./015-interactive-sandbox-ui/spec.md) | Interactive Public Sandbox UI | Implemented |
