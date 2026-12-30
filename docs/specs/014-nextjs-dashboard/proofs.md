# 014-nextjs-dashboard proofs

**HEAD**: 0b1db76
**Tree**: clean
**Shell**: /usr/bin/bash -o pipefail
**Result**: 30 pass, 0 fail

| Check | Proof | Result |
| --- | --- | --- |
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
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-02 derives 32-byte AES key via SHA-256 for 32-byte and longer secrets and rejects short production secrets 12ms
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-03 returns 503 on gateway outage/5xx and 502 on unexpected non-200 status without cookie 9ms
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-04 redirects unauthenticated page requests to /login and returns 401 on proxy routes 8ms
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-05 clears session cookie on logout and upstream 401 and invokes unauthorized redirect 155ms
 ✓ src/test/auth.test.tsx > BFF Auth & Session (DAUTH-01..06) > DAUTH-06 enforces allowlist, rejects dot segments and wrong verbs, blocks CSRF, strips inbound headers, and sanitizes overview 21ms
 ✓ src/test/refresh-ci.test.tsx > Auto-Refresh & CI Workflow (DREF-01, DCI-01) > DREF-01 polls every 30s when enabled, pauses when tab is hidden, and cleans up timers on unmount 142ms
 ✓ src/test/refresh-ci.test.tsx > Auto-Refresh & CI Workflow (DREF-01, DCI-01) > DCI-01 defines frontend job in .github/workflows/ci.yml running npm ci, lint, typecheck, test, and build 1ms

 Test Files  7 passed (7)
      Tests  29 passed (29)
   Start at  17:08:04
   Duration  6.41s (transform 1.37s, setup 1.75s, collect 3.26s, tests 3.75s, environment 4.96s, prepare 1.15s)

npm notice run tokengate-dashboard@0.1.0 test
npm notice run vitest --run --reporter=verbose
```
