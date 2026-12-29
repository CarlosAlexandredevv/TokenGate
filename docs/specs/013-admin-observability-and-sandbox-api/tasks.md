# Admin Observability & Sandbox API Tasks

## Slices

- [x] **S1 — SDD & Config/Migration Foundation**: Write Spec 013 docs, add `006_add_observability_indexes.sql`, add CORS & Sandbox env vars to `internal/config` and `.env.example`.
- [x] **S2 — Analytics & Circuit Breaker Inspection**: Implement `internal/analytics` (`Reader`, `PostgresReader`, `MemoryReader`) and `breaker.Inspector` / `RedisBreaker.Inspect` / `MemoryBreaker`.
- [x] **S3 — Admin Observability, Sandbox API & CORS Middleware**: Implement `/admin/metrics/overview`, `/admin/logs`, `/admin/routes`, `/sandbox/chat/completions`, `WithCORS`, and wire into `cmd/gateway/main.go`.
- [x] **S4 — Comprehensive Tests & Verification Gate**: Write unit/integration tests covering all acceptance criteria under `go test -race -count=1 ./...`, update `proofs.md`, `verification.md`, `STATE.md`, `docs/specs/README.md`, and verify all local gates.
