# RouteVPN dashboard

The browser front end of RouteVPN Core: one single-page app with three
areas, in Bangla and English, laid out for phones as well as desktops.

| Area | Path | Who | Needs |
| --- | --- | --- | --- |
| Account | `/app` | every signed-in user | — |
| Reseller | `/reseller` | users with the `reseller` role | two-step verification |
| Admin | `/admin` | staff (any permission) | two-step verification; pages and actions follow the user's permissions |

The API stays the only authority: hiding a button is a convenience, not a
control. Design and security decisions are in
[ADR-0029](../docs/architecture/architecture-decisions/0029-web-dashboard-and-cookie-token-transport.md).

## Running it

The compose stack builds the dashboard into the edge image
(`web/Dockerfile`; releases publish it as `ghcr.io/rtlbd/routevpn-core-web`,
deployed by digest through `ROUTEVPN_WEB_IMAGE`), so `docker compose up` serves it at
<http://127.0.0.1:8080>. For development with hot reload (Node.js 22):

```bash
npm ci
ROUTEVPN_API=http://127.0.0.1:8080 npm run dev     # http://127.0.0.1:5173, /api proxied
```

| Script | Does |
| --- | --- |
| `npm run dev` | Vite dev server |
| `npm run build` | type check and production build into `dist/` |
| `npm run lint` / `npm run typecheck` | ESLint / TypeScript |
| `npm test` | unit tests (Vitest): translations, WireGuard key helpers |
| `npm run e2e` | browser tests against a running stack (below) |
| `npm run gen:api` | regenerate `src/api/schema.d.ts` from `../api/openapi/openapi.yaml` |
| `npm run check:api` | fail if `schema.d.ts` is out of date (CI runs this) |

After changing the OpenAPI document, run `npm run gen:api` and fix whatever
the type checker reports.

## Layout

```
src/api/        typed API client (openapi-fetch), token handling, errors
src/auth/       session provider: profile, permissions, sign-out
src/i18n/       en.ts and bn.ts (bn.ts must have the same shape; the compiler checks)
src/layout/     shell: sidebar, phone top bar, drawer, bottom tabs, area guards
src/ui/         small component set: buttons, fields, panels, tables, dialogs
src/lib/        formatting (money in minor units, dates), paging, WireGuard keys
src/pages/      auth/, app/, reseller/, admin/
e2e/            Playwright tests (desktop and phone)
```

## How it handles tokens

- The refresh token lives in an `HttpOnly` cookie that scripts cannot read
  (`X-Token-Transport: cookie`). The access token is kept in memory only, so
  a reload resumes the session with one refresh call.
- Refreshes are serialised across tabs with the Web Locks API. A request
  that gets `401` refreshes once and is retried once.
- Device keys are generated in the browser (X25519). The private key goes
  into the configuration file and QR code shown once, and is never sent or
  stored.

## Design rules

The look is deliberately plain: a warm paper background, ink text, hairline
borders, no shadows, gradients or emoji, one green signal colour for
"working" states, tabular figures for numbers. Colours are CSS variables in
`src/styles.css` with a dark theme. On phones tables turn into cards,
dialogs into bottom sheets, and the account area gets a bottom tab bar.
Copy is short and says what happens; every string exists in both languages
(`src/i18n/keys.test.ts` fails otherwise).

## Browser tests

`e2e/` runs against the full stack through Nginx, so the real
Content-Security-Policy and cookies are tested, at desktop size and as an
iPhone 13 in Chromium. They register a customer (the confirmation mail is
read from Mailpit), sign in, reload, check the cookie flags, and fail on any
console error or CSP violation. On a phone they also check the menu
drawer (focus trap, Escape, focus back to the menu button).

The staff test (`e2e/cards.spec.ts`, desktop only) needs two superadmins
made with `admin create-superadmin`, neither with 2FA yet:
`ROUTEVPN_E2E_ADMIN_EMAIL`/`_PASSWORD` creates a card batch in the
browser, and `ROUTEVPN_E2E_APPROVER_EMAIL`/`_PASSWORD` approves it through
the API (a staff batch needs a second administrator). The test turns 2FA
on for both, creates a hidden plan of its own, runs the card manager end
to end and opens the sessions page. It skips when either account is not
set. Use new accounts for each run, and never the one `make e2e` uses: the
Go tests skip when their superadmin already has 2FA. CI makes them.

```bash
docker compose up -d --wait
npm run e2e   # ROUTEVPN_WEB_URL / ROUTEVPN_MAIL_URL override the defaults
```

Registration is limited to 10 per hour per IP; repeated local runs can hit
it.

CI runs the browser tests in the official Playwright image
(`mcr.microsoft.com/playwright:v<version>-noble` in `.github/workflows/e2e.yml`),
whose browsers match one Playwright release. When `@playwright/test` changes,
move that image to the same version in the same change. `web.yml` fails
until the two agree. TypeScript stays on 5.x for now: `openapi-typescript`
7.13.0 accepts only `typescript@^5`, so Dependabot does not offer
TypeScript 7.

## Known limitations

- Card checkout depends on a payment provider, which the Core does not have
  yet: the plans page explains this and offers scratch cards instead.
- The admin overview is built from existing list endpoints; there is no
  aggregated statistics endpoint yet, so the figures cover the loaded data.
- The reseller ledger's "this month" figures are computed from the loaded
  pages of the ledger.
