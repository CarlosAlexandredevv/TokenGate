# 0003 — Monorepo layout with `app/backend/` and `app/frontend/`

- **Status:** Accepted
- **Date:** 2026-12-25

## Context

TokenGate combines a Go API gateway/worker and a Next.js observability dashboard in one repository. We need a top-level directory layout that keeps both stacks clearly separated and easy to navigate, build, and test independently.

## Decision

Adopt a symmetric monorepo layout grouped under `app/`:

- `app/backend/` — Go module (`go.mod`, `cmd/`, `internal/`).
- `app/frontend/` — Next.js dashboard and public Sandbox (Phase 3).
- Root — shared docs (`docs/specs/`, `docs/adr/`), `AGENTS.md`, `.github/`, and `docker-compose.yml`.

## Alternatives Considered

- **Go module at root + `web/`:** More idiomatic for standalone Go repos, but less symmetric when presenting a full-stack system alongside a Next.js frontend.
- **Separate repositories:** Harder to keep API contracts, specs, ADRs, and local `docker-compose.yml` in sync.

## Consequences

- Clear, symmetric boundary between Go and Next.js under `app/`, keeping root clean for docs, CI, and orchestration files.
- Go commands and CI jobs must run with `app/backend/` as their working directory.
