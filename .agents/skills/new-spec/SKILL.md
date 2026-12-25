---
name: new-spec
description: Use when the user asks to create a new feature specification, start a new SDD spec, or plan a feature before coding in TokenGate.
---

# Create a New Feature Spec (SDD)

1. List `docs/specs/` to find the highest existing 3-digit prefix (`NNN`). Start at `001` if none exist.
2. Copy `docs/specs/_template.md` to `docs/specs/NNN-short-kebab-name.md`.
3. Fill in every section concisely for **one PR-sized slice**:
   - Goal & Non-Goals
   - Exact HTTP/config/DB/Redis contract
   - Edge cases and failure codes (remember: client `4xx` never triggers fallback; no raw PII in logs)
   - Concrete, testable acceptance criteria
4. Add a row to the Index table in `docs/specs/README.md` with status `Draft`.
5. Ask the user to review the spec before implementing code.
