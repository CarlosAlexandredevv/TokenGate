---
name: open-pr
description: Use when the user asks to verify changes, commit on a branch, push, and open a pull request following TokenGate standards.
---

# Open a Pull Request

1. Ensure you are on a feature/docs/chore branch, never `main`.
2. Run local verification inside `app/backend/`:
   - `gofmt -l .` (must be empty)
   - `go vet ./...`
   - `go test -race ./...`
   - `go build ./...`
3. Check `git status` and `git diff` to ensure no secrets, `.env` files, or unrelated edits are staged.
4. Commit using Conventional Commits (`feat:`, `fix:`, `docs:`, `chore:`, `test:`, `refactor:`). **Never** add `Co-authored-by:` trailers.
5. Push the branch (`git push -u origin <branch>`).
6. Open the PR with `gh pr create --base main`, filling out `.github/pull_request_template.md` (Summary, Spec/ADR links, Changes, Verification).
