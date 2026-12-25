# Feature Specifications (SDD)

Every feature in **TokenGate** starts with a short, verifiable specification before implementation begins.

## Naming & Lifecycle

- File format: `docs/specs/NNN-short-name.md` (zero-padded 3-digit sequence, e.g., `001-local-config.md`).
- Start from [`_template.md`](./_template.md).
- Keep specs focused on **one PR-sized slice**: contract, invariants, edge cases, and acceptance criteria.
- Status values: `Draft` -> `Approved` -> `Implemented` (or `Superseded`).

## Index

| ID | Title | Status |
| --- | --- | --- |
| [001](./001-local-config-and-health.md) | Local Infra, Config Loader, and Health Endpoint | Implemented |
| [002](./002-mock-provider-and-chat-completions.md) | Mock Provider and POST /v1/chat/completions | Implemented |
