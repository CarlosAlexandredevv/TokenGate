# AGENTS.md

Instructions for AI coding agents working in **TokenGate** - a multi-tenant AI Gateway written in Go exposing an OpenAI-compatible `POST /v1/chat/completions` API with resilience, cost governance, PII protection, and asynchronous telemetry.

## Repository Layout

- `app/backend/` - Go module (`go.mod`, `cmd/`, `internal/`).
  - `app/backend/cmd/gateway/` - HTTP proxy entrypoint (`main.go`).
  - `app/backend/cmd/worker/` - Async telemetry worker consuming Redis Streams (planned).
  - `app/backend/internal/config/` - Environment and runtime configuration.
  - `app/backend/internal/handler/` - HTTP handlers and middleware.
  - `app/backend/internal/provider/` - Provider adapters and Mock Provider.
- `app/frontend/` - Next.js dashboard and public Sandbox (planned, Phase 3).
- `docs/specs/` - Feature specifications and SDD workspace managed by `tlc-spec-driven` (`STATE.md`, legacy single-file `001`–`002`, and `NNN-short-name/` folders from `003` onward).
- `docs/adr/` - Architecture Decision Records.
- `.agents/skills/` - Agent skills: `tlc-spec-driven` (Tech Leads Club SDD framework) and repo workflows (`new-adr`, `open-pr`, legacy `new-spec`).
- `.github/` - CI workflow and pull request template.

## Commands

Run Go commands from `app/backend/`:

```bash
# Format check (must produce no output)
gofmt -l .

# Static analysis
go vet ./...

# Unit/integration tests with race detector
go test -race ./...

# Build all packages
go build ./...

# Run gateway locally
go run ./cmd/gateway
```

## Development Workflow (SDD + PRs)

1. **No direct commits to `main`.** Every change goes through a branch and a Pull Request.
2. **Spec first for features (`tlc-spec-driven`).** Before implementing behavior, follow `.agents/skills/tlc-spec-driven/SKILL.md` (Specify → Design → Tasks → Execute, auto-sized by complexity), storing all artifacts under `docs/specs/` (`docs/specs/NNN-short-name/` and `docs/specs/STATE.md`). Existing single-file specs `001`–`002` remain in `docs/specs/`.
3. **ADR for architectural decisions.** Record non-trivial choices in `docs/adr/NNNN-short-name.md` using `docs/adr/_template.md` (see `.agents/skills/new-adr/SKILL.md`).
4. **Minimal, idiomatic Go.** Prefer the standard library (`net/http`, `context`, `log/slog`, `testing`) over heavy frameworks. Avoid premature abstractions and unnecessary dependencies.
5. **Test every non-trivial behavior.** Cover edge cases listed in the spec's acceptance criteria.
6. **Conventional Commits, no co-author trailers.** Use `feat:`, `fix:`, `docs:`, `chore:`, `test:`, `refactor:`. Do not add `Co-authored-by:` trailers.

## Security & Domain Rules (Non-Negotiable)

- Never commit `.env` files, real API keys, or secrets (keep `.env.example` sanitized).
- Store virtual API keys (`sk-gw-...`) as cryptographic hashes only; never log or persist plaintext keys after creation.
- Provider API keys (OpenAI, Anthropic, Gemini) stay strictly server-side.
- Audit/telemetry logs must never store raw PII.
- Client `4xx` errors must never trigger provider fallbacks.

## Do Not Touch

- Existing accepted ADRs in `docs/adr/` (supersede with a new ADR instead of rewriting history).
- `.github/workflows/ci.yml` checks without explicit justification in the PR.
