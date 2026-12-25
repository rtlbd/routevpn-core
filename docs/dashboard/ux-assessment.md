# Dashboard UX Assessment and Redesign Plan

- **Status:** Assessment of `web/` as of December 2026, with **proposals**.
  Nothing in the "Proposals" sections is implemented yet. Each needs its own
  change, with tests, before this document may call it implemented.
- **Baseline:** [design-system.md](design-system.md) describes what exists.

## Summary

The dashboard is already coherent. It has a deliberate visual language, one
component set, light and dark themes, two languages, a phone layout, typed
API calls generated from OpenAPI, and permission-aware navigation. It does
not need a new framework or a new look. The work left is mostly:

- consistency and robustness in shared components;
- a few modules the API supports but the dashboard does not show;
- accessibility gaps in the custom (non-Radix) parts of the shell.

## Module coverage

This table compares the modules in the brief with what the API and the
dashboard have today. "API" means an endpoint exists in
`internal/app/api/v1/routes.go`.

| Module | API | Dashboard | Note |
|---|---|---|---|
| Overview (admin) | lists only | `/admin` | Figures are computed from loaded lists. No aggregate endpoint exists. |
| Users, roles, admin accounts | yes | `/admin/users`, `/admin/roles` | Staff are users with roles; there is no separate "admin accounts" module. |
| Plans, pricing | yes | `/admin/plans`, `/admin/pricing` | |
| Subscriptions | yes | `/admin/subscriptions`, user detail | |
| Nodes, node health, setup | yes | `/admin/nodes`, `/admin/nodes/$id` | Heartbeats, certificates, IP pools, probe and reconcile are on the node page. |
| VPN engine settings (ADR-0035) | `GET`/`PUT /admin/vpn/settings`, `POST …/preview` | `/admin/vpn-settings` | The values every managed engine runs, as `Key = Value` text (pasting an `[Interface]` section keeps only those values; private keys and addresses are dropped in the browser). It also shows each engine's sync state and can start from an engine's own values. Saving is a check (preview), then a confirmation of the number of connections that stop working. Refreshes every 30 s. |
| Fleet (ADR-0048) | `GET /admin/vpn/fleet`, `PUT /admin/nodes/{id}/fleet`, `Node.fleet`/`fleet_enabled`, `GET /admin/peers?scope=` | `/admin/vpn-settings`, `/admin/nodes`, node page, `/admin/peers` | VPN settings shows the fleet mode, eligible nodes, installations, coverage (the worker's snapshot, "not counted yet" when it is missing or older than 10 minutes, never 0), late renewals, shared keys and the fleet address pools; read every 60 s, not on focus. The node list has a Fleet column (only once a node carries fleet state or is allowed) and leaves fleet nodes out of the peer total; a fleet node shows its engine's peer count without a `max_peers` share. The node page explains eligibility (every reason the API returns) and allows or stops the fleet (`nodes:write`, confirmation dialog, no reason field). Peers filter and show the scope (connection or fleet). |
| App info (ADR-0038, ADR-0050, ADR-0051, ADR-0053) | `GET`/`PUT /admin/app-info`, `GET /admin/app-pages`, `PUT /admin/app-pages/{page}` | `/admin/app-info` | What `GET /api/v1/app/config` serves to the mobile apps, in five tabs (`?tab=`): the renew, support and website links, the taglines and company, the pages (FAQ, privacy policy, terms: `&page=`; sections that open in place and move by their grip, dragged or with the arrow keys), the login screen's notice and banner, and the VPN page's banner. A green dot marks a screen that shows something now; its tab says until when, or that it has ended, and draws the app's screen from the form in Bangla or English. Forms are edited in place; Remove empties a part and Save applies it. Read-only with `app:read`. A save sends its own tab's values with the stored rest and the generation it started from (`login` or `home` only from their own tab): on `409` the form loads the newer values and says so; `422` errors show under their fields. Unsaved changes ask before the tab or the page changes. |
| Peers | yes | `/admin/peers` | |
| VPN sessions (fleet-wide) | `GET /admin/vpn-sessions` | `/admin/sessions` | Newest 200, filtered by e-mail (with `users:read`), node and open/all; refreshes every 30 s. A row names the account and the device, by short ID when the caller may not read them. |
| Where a VPN connection comes from (ADR-0058) | `ip`, `country`, `first_ip`, `first_country` of a session; `vpn_ip`, `vpn_country` of a device | `/admin/sessions`, user detail; `/app/devices`, `/app/servers` | The column "From": country, address, and the address at the start when it changed; a dash when none was reported. The note under each list links to DB-IP, as its licence requires. Not shown to resellers. |
| Devices | per user | user detail; `/app/devices` | |
| Usage, bandwidth | per user | user detail; `/app` chart | No fleet-wide usage endpoint (known limitation). |
| Payments, invoices | yes | `/admin/payments`, `/app/billing/history` | No real payment provider (known limitation). The customer's invoices and past plans are one link away from the wallet. |
| Customer wallets (ADR-0054) | `/wallet*`, `/admin/wallet/*`, `/admin/users/{id}/wallet*` | `/app/billing`, `/app/plans`, `/admin/payments`, user detail, `/admin` | `/app/billing` is the wallet: balance, pending top-ups (with Cancel), the latest declined one for 7 days, the ledger. The top-up form offers only the methods the API lists; with none it says that top-ups are not available. The balance is read every 30 s while a top-up waits. `/app/plans` buys from the balance: the confirmation shows the balance after, or what is missing and opens the top-up with that amount; a changed price is shown before buying again. A plan that was renewed or changed since the confirmation opened is not extended: the page says that nothing was bought. A suspended plan cannot be renewed; the page says so. `/admin/payments` opens on the top-ups (`?tab=topups`, pending first, `&status=`); a payment status without a tab still opens the payments. A row opens the review (approve, or decline with a reason the customer reads). The numbers money is sent to are set there (`payments:write`), with the staff member's password and an authenticator code; the dialog reads them fresh each time it opens. The user page has the balance, the ledger with who acted, Add money and Correct (not on one's own or a deleted account); after a lost answer the dialog asks to check the ledger first, and the same input sends the same key. Deleting an account warns that the balance is lost. |
| Changing the plan (ADR-0056) | `/wallet/plan-changes`, `/devices/{id}` | `/app/plans` | The other plans have the button "Switch". A dialog says when the plan starts, what is paid today, how much data that adds and on which day the next payment comes, and that automatic renewal is on after a change at the end; a dearer plan the balance does not cover opens the top-up with the missing amount. Too many devices are listed there to be removed first. A plan that waits for the end of the term has its date on its card and can be cancelled there; the automatic renewal box is then about that plan. |
| Automatic renewal (ADR-0055) | `/wallet/auto-renew`, `/admin/users/{id}/wallet/auto-renew` | `/app/billing`, `/app/plans`, `/app`, user detail | A switch under the balance and above the plans, with one sentence: what is taken, when and for how many days, or what is missing. Too little money opens the top-up with the missing amount, less what waits for approval; a higher price, a shorter term or another plan asks the customer to agree to the price and the term again. It changes only when the server says so. Without a plan it is not shown; a plan that cannot renew shows it only while it is on. The overview does not warn about the end of a plan that will renew, and otherwise leads to the wallet, or says that a top-up waits for approval. Staff see the state in the wallet panel and cannot change it. |
| Scratch cards | yes | `/admin/cards`, `/reseller/cards` | |
| Resellers | yes | `/admin/resellers`, `/reseller/*` | |
| Audit logs | yes | `/admin/audit` | |
| IP allocation | per node | node page | |
| Core–Agent sync status | per node (`stream_*`, heartbeats, reconcile) | node page | |
| API keys | resellers only (ADR-0052) | `/reseller/api`, `/admin/resellers/{id}` | None for staff or customers: do not build without an approved backend design. |
| System settings | **no** (config is environment-only, ADR-0005) | — | Do not build. |
| Monitoring, alerts | Prometheus and Grafana | — | Operators use Grafana. Do not duplicate it in the dashboard. |

## Findings

### Consistency and structure

> Findings 1–3 are implemented: list filters live in the URL
> (`lib/search.ts`), `regionName` is in `lib/format.ts`, and the three
> large pages are split into panel modules.

1. **Filter state is lost on navigation.** List filters (`Users`, `Nodes`,
   `Peers`, `Subscriptions`, `Payments`, `Audit`) live in `useState`, so
   going back from a detail page resets them, and a filtered view cannot be
   linked. TanStack Router supports typed search params (`validateSearch`).
2. **Cross-area imports.** `regionName` lives in `pages/app/ConfigFlow.tsx`
   and is imported by three admin pages. Formatting helpers belong in
   `lib/`.
3. **Large page files.** `pages/cards/CardManager.tsx` (669 lines),
   `pages/admin/User.tsx` (569) and `pages/app/Account.tsx` (419) mix data
   fetching, forms and layout. Split them along panel boundaries when you
   next change them, not as a standalone rewrite.
4. **No breadcrumbs.** Detail pages have a `BackLink`. That is enough at
   the current depth (two levels); breadcrumbs are not needed yet.

### Feedback states

> Findings 5–11 are implemented: `DataTable` and `UsageChart` have
> skeletons and error states, nodes, plans and roles sort, and
> `NodeLoad` shows high load with an icon and a label, not colour alone.

5. **Loading is a line of text.** `DataTable` and `UsageChart` render
   "Loading…". Skeleton rows sized like the real rows would stop the layout
   from jumping, and they suit the hairline style.
6. **Errors from list queries** are not always shown. Several pages pass
   `loading` and `rows` to `DataTable` but no error, so a failed query
   looks like an empty list. `DataTable` should accept an `error`.
7. **No sorting** in `DataTable`. Sorting is only honest where the API
   sorts or the full set is loaded (nodes, plans, roles). Never sort one
   page of a cursor-paginated list on the client.

### Accessibility

8. **Phone drawer** (`layout/Shell.tsx`) is a plain `div`. It has no
   dialog role, no focus trap, and no Escape handling. Radix Dialog, which
   the project already uses, would provide all three.
9. **Untranslated labels.** `aria-label="Menu"` and `"Close"` in the shell
   and `"Loading"` in `router.tsx` are English-only.
10. **Clickable table rows** are `<tr onClick>` on desktop. They cannot be
    reached by keyboard (the phone cards are buttons). Put a real link in
    the primary cell, or make rows focusable with key handling.
11. **Colour-only meters.** `NodeLoad` shows load as a bar whose colour
    changes. The figure next to it covers screen readers, but the warning
    threshold is only visual.

### Information density

12. **The admin overview** repeats the node table below the stats. A
    compact "needs attention" list (unhealthy nodes, payments in review,
    failed peers) is more useful than a second full table. Implemented for
    unhealthy nodes and payments in review. Failed peers are not included:
    `GET /admin/peers` filters only by `all` and `live`, so this needs an
    additive `status=failed` (or a count) first.

## Proposals, in order

Each step is one pull request. It reuses `web/src/ui`, changes no API
contract unless stated, and ships with tests and both translations.

1. **Done.** **Shell accessibility.** Rebuild the phone drawer on Radix Dialog.
   Translate the shell's aria-labels. Make table rows keyboard-reachable.
   (Findings 8–10.)
2. **Done.** **`DataTable` states.** Add skeleton rows, an `error` prop that shows
   `ErrorNote`, and optional sorting for fully loaded lists.
   (Findings 5–7.)
3. **Done.** **URL-backed filters** on admin lists through `validateSearch`.
   (Finding 1.) The node list also has "Show decommissioned" (`?gone=true`,
   which asks the API for `include_decommissioned=true`).
4. **Done.** **Fleet sessions page** at `/admin/sessions` over
   `GET /admin/vpn-sessions` (permission `peers:read`). Add it to the admin
   navigation. (Module gap.)
5. **Done** (without failed peers, see finding 12). **Overview "needs attention"** that combines unhealthy nodes, payments
   in review and failed peers, and drops the duplicate node table.
   (Finding 12.)
6. **Aggregate statistics endpoint** (backend, needs an API design and an
   ADR). It would replace client-side counting on the overview. Only
   after 1–5.
7. **Done.** **Phone layout of the node pages.** The node list opens with a
   fleet overview (nodes, problems, active peers against the capacity of
   enabled nodes, traffic; load and traffic add up only nodes whose
   heartbeat is current). On phones its filters become health chips with
   counts plus a filter sheet, and each node is a three-line card (name and
   health; city, region and last heartbeat; load and state). The node page
   puts its sections behind sticky tabs (summary, peers, heartbeats,
   certificates), shows state buttons full width, and moves decommission and
   delete into a "Danger zone" panel at the end of the summary. Desktop
   layouts are unchanged. `DataTable` gained an optional `card` render for
   the phone list.
8. **Done.** **Node latency.** The node's round trip to the Core, reported by
   the Agent with each heartbeat (`round_trip_ms`, Agent 0.1.3 and later),
   shows on the phone card, as a desktop column, as the fleet average with
   the slowest node in the overview, on the node page and in the heartbeat
   history. Above 500 ms it is shown in the warning tone; nodes that stopped
   reporting show none. It measures node to Core, not customer to node.

Steps 1–5 and 7 need no backend change. Validate each with the commands in
[CLAUDE.md](../../CLAUDE.md#testing-requirements) and with the Playwright
suite at both desktop and phone sizes.
