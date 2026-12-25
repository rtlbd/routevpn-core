# Dashboard Design System

- **Status:** Describes the dashboard in `web/` as implemented (December 2026).
  Proposals are kept apart in [ux-assessment.md](ux-assessment.md).
- **Code:** tokens in `web/src/styles.css`, components in `web/src/ui/`,
  the shell in `web/src/layout/`.
- **Decisions:** [ADR-0029](../architecture/architecture-decisions/0029-web-dashboard-and-cookie-token-transport.md)
  (one SPA, same origin, cookie refresh token, CSP).

## Character

The dashboard is an operator's console. It is not a marketing page. The
existing rules, from `web/README.md` and the header of `styles.css`:

- warm paper background, ink text, hairline borders instead of shadows;
- **one signal colour** (green), used only for "working" states;
- tabular figures for every number (`num` utility);
- no gradients, no glass, no emoji, no decorative illustration;
- short copy that says what happens, in **English and Bangla**;
- built for phones as well as desktops: tables turn into cards, dialogs into
  bottom sheets, and the account area gets a bottom tab bar.

Any redesign keeps this character. Products such as Cloudflare, Stripe,
Linear and Vercel are useful as references for density and hierarchy. Do
not copy their visual identity.

## Tokens

Every colour is a CSS variable, with a dark theme under `[data-theme="dark"]`.
Tailwind v4 exposes them through `@theme inline`, so classes read
`bg-surface`, `text-muted`, `border-line` and so on. **Never use raw hex
values or Tailwind palette colours (`bg-gray-100`, `text-green-600`) in
components.**

| Token | Use |
|---|---|
| `bg` | page background |
| `surface` / `surface-2` | panels, hover and selected rows, inset controls |
| `line` / `line-strong` | hairlines / control borders, meter tracks |
| `ink` / `ink-2` / `muted` | primary text, secondary text, labels and hints |
| `signal` / `signal-soft` | healthy, active, succeeded; focus ring |
| `warn` / `warn-soft` | needs attention, maintenance, draining, review |
| `danger` / `danger-soft` | failed, unhealthy, destructive actions |
| `info` / `info-soft` | pending, provisioning, informational |

| Other tokens | Values |
|---|---|
| Fonts | `font-sans`: IBM Plex Sans, then Noto Sans Bengali (reversed when `lang="bn"`); `font-mono`: IBM Plex Mono. Self-hosted through `@fontsource` (CSP `font-src 'self'`). |
| Base size | 15px body, 1.5 line height |
| Type scale in use | page title 20–22px semibold; panel titles and table headers 12–13px uppercase with 0.06em tracking; stat values 22px semibold; secondary text 12.5–13.5px |
| Radius | `--radius-sm` 3px (badges), `--radius` 5px (controls), `--radius-md` 6px (panels, dialogs) |
| Elevation | none on panels. Only floating layers (dialog, menu, toast) have a shadow. |
| Focus | 2px `--focus` outline with 2px offset on `:focus-visible` |

The type scale uses arbitrary values (`text-[12.5px]`, `text-[13px]`). Reuse
the sizes listed above; do not add new ones.

## Components (`web/src/ui`)

| Component | Purpose | Notes |
|---|---|---|
| `Button` | `primary` (ink), `secondary`, `ghost`, `danger`; sizes `sm`, `md` | `busy` shows a spinner and disables the button |
| `Input`, `Select`, `Textarea`, `Checkbox` | form controls | `aria-invalid` turns the border red |
| `Switch` | a setting that takes effect at once: label, one line on what it does, and a `role="switch"` button | shows `checked` as given, so change it when the server has, not before; `busy` keeps the focus and ignores clicks; 40px touch height; the knob's side tells the state, not only the colour. In a form that is saved, use `Checkbox` |
| `Field` | label, control, hint and error, with the ids wired up | render-prop: `{(p) => <Input {...p} />}` |
| `Panel` | the only container style: bordered section with an optional title bar and actions | `flush` for tables and lists |
| `PageHeader` | page title, lead text, actions, optional back link | |
| `Stat`, `StatRow` | labelled figures in a hairline-divided row | **no trend arrows**: the API has no history to back them |
| `DefList` | key/value list for detail views | |
| `Empty` | empty state with title, explanation and action | |
| `DataTable`, `LoadMore` | table on `md+`, card list on phones; `primary`, `numeric`, `desktopOnly` columns; optional `card(row)` replaces the phone card's body | skeleton rows while the first load runs; `error` + `onRetry` show `ErrorNote` (in place of the empty state, or above stale rows); a column's `sort` accessor makes its header a sort button (asc, desc, off) and adds a sort select on phones; clickable rows are focusable and open with Enter or Space |
| `Badge` (`Tone`) | status pill with a dot | tones `ok`, `warn`, `danger`, `info`, `neutral` |
| `Dialog`, `DialogActions` | Radix dialog: centred on `sm+`, bottom sheet on phones | `wide` for forms |
| `useToast` / `ToastProvider` | transient confirmation (`ok`) or failure (`danger`) | at most three visible |
| `Copy` | monospace value with a copy button | |
| `ErrorNote`, `useErrorText`, `fieldErrors` | API errors translated by code, with the request ID | 422 details map to fields |

Shared pieces outside `ui/`:

- `pages/status.tsx`, `Status`: maps every API status string to a tone and
  a translated label. Add new statuses there, not in pages. `TopupStatus`
  is the same for wallet top-ups, where pending means that staff must act.
- `pages/BackLink.tsx`: the back link of detail pages.
- `pages/location.tsx`: `Origin` with `LocationNote` for where a request came
  from (Cloudflare, ADR-0049), `VpnOrigin` with `VpnOriginNote` for where a
  VPN connection comes from (DB-IP, ADR-0058). Each list shows the note of
  its own source; the DB-IP link is a licence condition.
- `pages/wallet/`: what the customer's and the staff's wallet pages share:
  `Choice` (one of a few options as buttons), `Line` (label and figure),
  `Moves` (the ledger), `TopUpDialog`, `AutoRenew` (the switch and what the
  next renewal needs) and the queries.
- `layout/LangSwitch.tsx`: the language switch of the public pages.
- `pages/admin/common.tsx`: `ActionButton` (confirmation dialog with an
  optional audit reason), `NumberField`, `Filters`.
- `layout/Shell.tsx`: sidebar on `md+`; top bar, drawer and bottom tabs on
  phones; account menu with language and theme. The phone drawer is a
  Radix Dialog (focus trap, Escape, focus back to the menu button) and
  closes on navigation or when the window grows to the sidebar layout.
  Every `aria-label` is translated.
- `layout/areas.tsx`: the three areas, their navigation, and the
  permission filter for admin navigation.
- `lib/format.ts`: `money` (minor units), `moneyShort` (without the decimals
  of a whole amount; wallets and the customer's plans), `num`, `bytes`, `date`,
  `dateTime`, `dayMonth`, `relative`, `daysUntil`, `shortId`. All locale-aware.
- `lib/paging.ts`: `useBeforePages` and `useCursorPages`, matching the two
  pagination styles of the API.
- Charts: Recharts, one chart so far (`pages/app/UsageChart.tsx`) in `ink`
  and `line-strong`. The `dataviz` guidance applies to new charts.

## Patterns

- **Status** is always a `Status` badge, never coloured text alone.
- **Destructive or audited actions** go through `ActionButton` with
  `reason` when the API records one. The confirm button repeats the verb.
- **Lists** use `DataTable` in a `flush` `Panel`, with filters in the
  panel's `actions` (`Filters`) and `LoadMore` for paging. Pass the
  query's `error` and `onRetry={() => void q.refetch()}` so a failed
  query never looks like an empty list. Give columns a `sort` accessor
  only when the whole set is loaded (nodes, plans); never sort one page
  of a cursor-paginated list on the client.
- **Filters live in the URL.** Each admin list route declares
  `validateSearch` with a validator from `lib/search.ts`: unknown or
  invalid values fall back to the default, defaults are left out of the
  URL, and free text is trimmed and capped. Pages write with
  `navigate({ search, replace: true })`; text inputs go through
  `useDebouncedParam` (300 ms) so typing stays responsive and history is
  not flooded. Filtered views can be linked (the overview's "Needs
  attention" rows do).
- **Detail pages** use `PageHeader` with a back link, `Panel` and `DefList`,
  and actions in the header.
- **Forms** sit in a `Dialog`, use `Field` with `fieldErrors(m.error)`, and
  show `ErrorNote` only when the error has no field details. A settings
  page may edit in place instead (`pages/admin/appinfo/`): a card with Save
  in its footer, disabled until something changed, and `useBlocker` with a
  `Dialog` before unsaved changes are lost.
- **Requests that move money** send an `Idempotency-Key` from `RequestKey`
  (`lib/wallet.ts`): the key stays while the outcome is unknown and is
  replaced after a definite refusal. Hold it in the page, not in the dialog,
  so that closing the dialog does not lose it.
- **Payment references** are typed by staff, never filled in: the API
  accepts each once.
- **Password and code again** (settings that can cost money): `PasswordField`,
  `CodeField` and `useReauthErrors` of `pages/app/account/Reauth.tsx`.
- **Numbers** use `num` and the formatters. Money is always minor units
  plus currency.
- **Permissions** decide what is shown (`useAuth().can`), but the API is
  the authority. A hidden button is a convenience, not a control.
- **Copy** exists in `en.ts` and `bn.ts` with the same keys
  (`i18n/keys.test.ts`).
- **Raw colours** appear only in the drawing of the mobile app
  (`pages/admin/appinfo/preview.tsx`): they are the app's, not ours.
- **Real data only.** Figures come from API responses. The admin overview
  counts loaded lists because no aggregate endpoint exists; label such
  figures honestly and never pad them with placeholders.

## Accessibility baseline

What already exists:

- `:focus-visible` outline;
- `Field` wires up `label`, `aria-describedby` and `aria-invalid`;
- Radix dialog and menu handle focus trap, Escape and ARIA roles;
- `ErrorNote` uses `role="alert"`, toasts sit in an `aria-live` region;
- `prefers-color-scheme` drives the `system` theme.

Gaps are listed in [ux-assessment.md](ux-assessment.md#accessibility).
