---
name: new-spec
description: Use when the user asks to create a new feature specification, start a new SDD spec, or plan a feature before coding in TokenGate.
---

# Create a New Feature Spec (SDD)

Use `.agents/skills/tlc-spec-driven/SKILL.md` as the primary workflow. All specs live under `docs/specs/`:

1. List `docs/specs/` to find the highest existing 3-digit prefix (`NNN`). Start at `003` or the next sequence number.
2. Create `docs/specs/NNN-short-kebab-name/spec.md` (following `tlc-spec-driven` Specify rules, EARS criteria, and `validate_spec.py`).
3. Add a row to the Index table in `docs/specs/README.md` with status `Draft`.
4. Stop for user approval of the spec before Design, Tasks, or code.
