# Next.js Observability & Management Dashboard Tasks

**Approved**: 2026-12-30 - user: "Sim"
**Slice gate**: `npm --prefix app/frontend test -- --run`
**Run all**: `npm --prefix app/frontend test -- --run --reporter=verbose`
**Build**: `npm --prefix app/frontend run lint; npm --prefix app/frontend run typecheck; npm --prefix app/frontend test -- --run; npm --prefix app/frontend run build`

## Slices

- [x] **S1** Scaffold Next.js App Router app, design system, Web Crypto BFF auth, login page, and App Shell - DAUTH-01..06, DSHELL-01..02
  Where: `app/frontend/package.json`, `app/frontend/next.config.ts`, `app/frontend/tsconfig.json`, `app/frontend/vitest.config.ts`, `app/frontend/src/app/globals.css`, `app/frontend/src/lib/{env,session,types,sanitize,proxy,api-client}.ts`, `app/frontend/src/middleware.ts`, `app/frontend/src/app/api/auth/{login,logout}/route.ts`, `app/frontend/src/app/api/admin/[...path]/route.ts`, `app/frontend/src/app/layout.tsx`, `app/frontend/src/app/login/page.tsx`, `app/frontend/src/app/(dashboard)/layout.tsx`, `app/frontend/src/components/{ThemeProvider,ThemeScript,AppShell,AuthBoundary,StateBlocks,StatusBadge}.tsx`, `app/frontend/src/test/{auth,shell}.test.tsx`
- [x] **S2** Build Overview metrics & spend dashboard with custom SVG charts and formatters - DOVW-01..04
  Where: `app/frontend/src/lib/format.ts`, `app/frontend/src/components/Charts.tsx`, `app/frontend/src/app/(dashboard)/page.tsx`, `app/frontend/src/components/OverviewClient.tsx`, `app/frontend/src/test/overview.test.tsx`
- [x] **S3** Build privacy-safe request telemetry Logs page, filter query builder, pagination, and detail drawer - DLOG-01..04
  Where: `app/frontend/src/lib/logs.ts`, `app/frontend/src/app/(dashboard)/logs/page.tsx`, `app/frontend/src/components/{LogsClient,LogDetailDrawer}.tsx`, `app/frontend/src/test/logs.test.tsx`
- [x] **S4** Build Routes & live circuit breaker inspection page - DRTE-01..03
  Where: `app/frontend/src/app/(dashboard)/routes/page.tsx`, `app/frontend/src/components/RoutesClient.tsx`, `app/frontend/src/test/routes.test.tsx`
- [x] **S5** Build Virtual API Keys management page (list, tenant filter, create with one-time modal, confirmed revoke) - DKEY-01..05
  Where: `app/frontend/src/lib/keys.ts`, `app/frontend/src/app/(dashboard)/keys/page.tsx`, `app/frontend/src/components/{KeysClient,CreateKeyModal,OneTimeKeyModal,RevokeKeyDialog}.tsx`, `app/frontend/src/test/keys.test.tsx`
- [x] **S6** Add optional 30s auto-refresh toggle on Overview/Routes and sibling `frontend` job in GitHub Actions CI - DREF-01, DCI-01
  Where: `app/frontend/src/components/AutoRefreshToggle.tsx`, `app/frontend/src/components/{OverviewClient,RoutesClient}.tsx`, `.github/workflows/ci.yml`, `app/frontend/src/test/refresh-ci.test.tsx`

## Checks

**C1** - Verify live visual layout, dark/light toggle, responsive viewports (`1440px`, `1280px`, `768px`, `390px`), and full login -> Overview -> Logs -> Routes -> API Keys -> Sign out flow in browser (DSHELL-01, DSHELL-02, DOVW-01, DLOG-01, DRTE-01, DKEY-01)
Proof: browser walk on local `next start` against mock/local gateway

## Handoff

**Settled mid-build:** none
**Dispatched:** none
**Walked:** none
