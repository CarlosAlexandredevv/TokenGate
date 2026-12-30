# 014-nextjs-dashboard proofs

**HEAD**: 5319c00
**Tree**: clean
**Shell**: /usr/bin/bash -o pipefail
**Result**: 30 pass, 1 fail

| Check | Proof | Result |
| --- | --- | --- |
| C1 | `browser walk on local next start against mock/local gateway` | **no picture** |
| DAUTH-01 | `run all` | pass |
| DAUTH-02 | `run all` | pass |
| DAUTH-03 | `run all` | pass |
| DAUTH-04 | `run all` | pass |
| DAUTH-05 | `run all` | pass |
| DAUTH-06 | `run all` | pass |
| DSHELL-01 | `run all` | pass |
| DSHELL-02 | `run all` | pass |
| DOVW-01 | `run all` | pass |
| DOVW-02 | `run all` | pass |
| DOVW-03 | `run all` | pass |
| DOVW-04 | `run all` | pass |
| DLOG-01 | `run all` | pass |
| DLOG-02 | `run all` | pass |
| DLOG-03 | `run all` | pass |
| DLOG-04 | `run all` | pass |
| DRTE-01 | `run all` | pass |
| DRTE-02 | `run all` | pass |
| DRTE-03 | `run all` | pass |
| DKEY-01 | `run all` | pass |
| DKEY-02 | `run all` | pass |
| DKEY-03 | `run all` | pass |
| DKEY-04 | `run all` | pass |
| DKEY-05 | `run all` | pass |
| DREF-01 | `run all` | pass |
| DCI-01 | `run all` | pass |
| Build | `npm --prefix app/frontend run lint` | pass |
| Build | `npm --prefix app/frontend run typecheck` | pass |
| Build | `npm --prefix app/frontend test -- --run` | pass |
| Build | `npm --prefix app/frontend run build` | pass |

## Output

`Run all` - exit 0

```
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-04 redirects unauthenticated page requests to /login and returns 401 on proxy routes 6ms
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-05 clears session cookie on logout and upstream 401 and invokes unauthorized redirect 129ms
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-06 enforces allowlist, rejects dot segments and wrong verbs, blocks CSRF, strips inbound headers, and sanitizes overview 34ms
 ✓ src/test/shell.test.tsx > App Shell & Theme (DSHELL-01..02) > DSHELL-01 renders exactly 4 English admin nav items and Sign out with no Sandbox link 229ms
 ✓ src/test/shell.test.tsx > App Shell & Theme (DSHELL-01..02) > DSHELL-02 defaults to dark mode, toggles to light mode, and persists preference in localStorage 94ms
 ✓ src/test/refresh-ci.test.tsx > Auto-Refresh & CI Workflow (DREF-01, DCI-01) > DREF-01 polls every 30s when enabled, pauses when tab is hidden, and cleans up timers on unmount 144ms
 ✓ src/test/refresh-ci.test.tsx > Auto-Refresh & CI Workflow (DREF-01, DCI-01) > DCI-01 defines frontend job in .github/workflows/ci.yml running npm ci, lint, typecheck, test, and build 1ms

 Test Files  7 passed (7)
      Tests  29 passed (29)
   Start at  17:01:01
   Duration  7.87s (transform 1.89s, setup 1.98s, collect 4.05s, tests 5.36s, environment 5.53s, prepare 1.25s)

npm notice run tokengate-dashboard@0.1.0 test
npm notice run vitest --run --reporter=verbose
```
