# Architecture Decision Records (ADRs)

ADRs capture significant technical decisions, the context behind them, alternatives considered, and trade-offs.

## Naming & Rules

- File format: `docs/adr/NNNN-short-name.md` (zero-padded 4-digit sequence).
- Start from [`_template.md`](./_template.md).
- Never rewrite an accepted ADR to change history. Create a new ADR that supersedes the old one and update the old ADR's status.

## Index

| ADR | Title | Status |
| --- | --- | --- |
| [0001](./0001-go-stdlib-first.md) | Go with a stdlib-first approach | Accepted |
| [0002](./0002-redis-streams-telemetry.md) | Redis Streams in Go for async telemetry | Accepted |
| [0003](./0003-monorepo-backend-frontend-layout.md) | Monorepo layout with `app/backend/` and `app/frontend/` | Accepted |
