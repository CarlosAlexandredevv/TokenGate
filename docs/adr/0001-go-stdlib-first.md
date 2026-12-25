# 0001 - Go with a stdlib-first approach

- **Status:** Accepted
- **Date:** 2026-12-25

## Context

TokenGate is a low-latency multi-tenant AI Gateway targeting `< 30 ms` P95 gateway overhead. The project is also an opportunity to build strong, idiomatic Go fundamentals without hiding HTTP, concurrency, and context semantics behind heavy frameworks.

## Decision

Build the gateway and worker in Go using the standard library (`net/http`, `context`, `log/slog`, `encoding/json`, `testing`) as the default. Add third-party dependencies only when they solve a clear, non-trivial problem (e.g., PostgreSQL driver, Redis client, OpenTelemetry SDK).

## Alternatives Considered

- **Full web framework (Gin / Fiber / Echo):** Faster initial boilerplate, but adds an extra abstraction layer and dependencies when Go's modern `net/http` `ServeMux` already handles routing and middleware cleanly.
- **Node.js / TypeScript:** Familiar ecosystem, but higher memory footprint and less suitable for the project's learning and low-overhead proxy goals.

## Consequences

- Fewer dependencies, faster builds, and direct visibility into request lifecycle, streaming SSE flushing, and cancellation.
- Slightly more explicit code for middleware chaining and request validation, kept small and easy to test.
