---
name: new-adr
description: Use when the user asks to document an architectural decision, record a trade-off, or create a new ADR in TokenGate.
---

# Create a New Architecture Decision Record (ADR)

1. List `docs/adr/` to find the highest existing 4-digit prefix (`NNNN`).
2. Copy `docs/adr/_template.md` to `docs/adr/NNNN-short-kebab-name.md`.
3. Fill in `Status`, `Date`, `Context`, `Decision`, `Alternatives Considered`, and `Consequences`.
4. Never edit an existing accepted ADR's decision; if replacing one, mark the old ADR `Superseded by NNNN`.
5. Add a row to the Index table in `docs/adr/README.md`.
