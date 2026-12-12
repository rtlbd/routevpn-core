---
name: dashboard-frontend
description: Implementing RouteVPN web dashboard code in web/ — React 19 + TypeScript pages and components, TanStack Router routes and TanStack Query data fetching through the typed openapi-fetch client, forms with Field/fieldErrors, permission-aware navigation, i18n (en/bn), token handling, Vitest and Playwright tests. Use for any change under web/.
---

# Dashboard frontend engineering

## Purpose
Ship dashboard changes that are typed end to end against the API, secure by
construction (ADR-0029), bilingual, and tested on desktop and phone.

## When to use
Any edit under `web/`. Load `dashboard-design-system` for visual decisions
and `api-contract` when the API changes.

## Project context
- Entry `web/src/main.tsx` (QueryClient defaults: 15 s staleTime, retry only
  network/5xx), routes in `web/src/router.tsx` (lazy route components per
  page), areas and nav in `web/src/layout/areas.tsx`.
- API: `web/src/api/client.ts` — `api.GET/POST/...` (openapi-fetch typed by
  `schema.d.ts`), `unwrap()` → data or `ApiError`, `idem()` for
  `Idempotency-Key`, `Schemas["X"]` types.
- Auth: `web/src/auth/session.tsx` (`useAuth()` → `profile`, `can(perm)`,
  `isStaff`, `isReseller`, `signOut`).
- Helpers: `lib/format.ts`, `lib/paging.ts` (`useCursorPages`,
  `useBeforePages`), `pages/status.tsx`, `pages/admin/common.tsx`
  (`ActionButton`, `Filters`).
- Scripts: `npm run dev|build|lint|typecheck|test|e2e|gen:api|check:api`
  (`web/README.md`). Node ≥ 22.12.

## Required workflow
1. Read the page you change and one similar page; reuse its query keys and
   patterns.
2. If the API changed: `npm run gen:api` first, then let `tsc` guide you.
3. Add the route (lazy) and nav entry (with `perm`) if it is a new page.
4. Implement with `useQuery`/`useMutation`; invalidate the right keys on
   success; toast on success; `ErrorNote`/`fieldErrors` on failure.
5. Add strings to `i18n/en.ts` and `i18n/bn.ts`.
6. Tests: Vitest for logic in `lib/` or pure helpers; Playwright in `e2e/`
   for flows (desktop + phone projects).
7. Run `npm run lint && npm run typecheck && npm test && npm run build && npm run check:api`.

## Technical rules
- No `fetch` to the API outside `client.ts`; no `any` (ESLint error); strict
  TS with `noUncheckedIndexedAccess`.
- Query keys are arrays starting with the area/resource
  (`["admin", "nodes", filter]`); mutations invalidate them.
- Polling only where data changes on its own (nodes: 30 s); never tight loops.
- Paging: use the hook matching the endpoint (cursor vs `before`); never sort
  or count a partial list as if it were complete.
- Permissions: hide/disable with `can()`, but always handle `403` from the
  API gracefully — the API is the authority.
- Money via `money(minor, currency)`; form input via `toMinor`.
- Bundle: admin code stays in lazy routes; new dependencies need a reason
  (chunk warning limit 400 kB).

## Security requirements
- Access token in memory only; refresh token is an HttpOnly cookie sent with
  `X-Token-Transport: cookie`; never use `localStorage`/`sessionStorage` for
  tokens or PII (only the `routevpn.signedIn` hint, theme and language).
- CSP: `script-src 'self'` — no inline scripts, `eval`, remote fonts/CDNs, or
  third-party analytics; `connect-src 'self'`.
- Device private keys are generated and kept (sealed) by the Core
  (ADR-0034). The full configuration comes from
  `GET /api/v1/devices/{id}/config`; never keep it in the query cache
  (`gcTime: 0`), storage or logs.
- Never render untrusted HTML (`dangerouslySetInnerHTML` is not used; keep it so).
- Recovery/invite tokens arrive in query strings; do not log or forward URLs.

## Quality checklist
- [ ] Typed against regenerated `schema.d.ts`; `check:api` clean
- [ ] Both translations; `keys.test.ts` passes
- [ ] Loading, empty, error, forbidden states handled
- [ ] Works at phone width; keyboard reachable
- [ ] No console errors (Playwright fails on them)

## Validation
`cd web && npm ci && npm run lint && npm run typecheck && npm test && npm run build && npm run check:api`;
with a running stack: `npm run e2e`. Report e2e as not run if no stack was available.

## Common mistakes
- Forgetting `bn.ts` (compiler and test fail).
- Calling `unwrap(api.GET(...))` outside a query and losing retries/caching.
- Showing figures computed from one page of a paginated list as totals.
- Importing helpers across areas (`pages/app/*` from admin pages) instead of `lib/`.
