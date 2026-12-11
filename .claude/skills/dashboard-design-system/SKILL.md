---
name: dashboard-design-system
description: Visual and UX design for the RouteVPN web dashboard (web/) — tokens, typography, components in web/src/ui, layouts for desktop and phone, states (loading, empty, error), status badges, charts, accessibility and the operator-console look. Use before and while designing or restyling any dashboard screen, component or flow, and when reviewing UI changes.
---

# Dashboard design system

## Purpose
Design screens that look like they were always part of this product: a
quiet, dense, trustworthy operator console — not a generic AI dashboard.

## When to use
New page or panel, redesign of an existing screen, a new shared component,
reviewing a UI diff. Pair with `dashboard-frontend` for implementation.

## Project context
- Baseline spec: `docs/dashboard/design-system.md` (read it first).
- Assessment and prioritised proposals: `docs/dashboard/ux-assessment.md`.
- Tokens: `web/src/styles.css` (light + `[data-theme="dark"]`, exposed to
  Tailwind v4 via `@theme inline`). Components: `web/src/ui/*`. Shell:
  `web/src/layout/Shell.tsx`. Status mapping: `web/src/pages/status.tsx`.
- Users: customers (often on phones, Bangla or English), resellers, staff.

## Required workflow
1. Inspect the current screen in code (and running, if a stack is up:
   `docker compose up -d --wait`, then <http://127.0.0.1:8080>).
2. List the real data available from the API for this screen
   (`api/openapi/openapi.yaml`). Design only with fields that exist.
3. Sketch the layout using existing primitives: `PageHeader` → `StatRow`
   (only real figures) → `Panel`s with `DataTable`/`DefList` → actions.
4. Specify every state: loading, empty (`Empty` with next action), error
   (`ErrorNote` with request id), no permission, phone layout.
5. Specify copy in both languages (short, says what happens).
6. Hand a written spec to the implementer; review the result at 1280×820 and
   iPhone 13 sizes in light and dark themes.

## Technical rules
- Colours only from tokens (`bg`, `surface`, `surface-2`, `line`,
  `line-strong`, `ink`, `ink-2`, `muted`, `signal`, `warn`, `danger`, `info`
  and their `-soft`). Green (`signal`) means "working"; never decorative.
- Typography: IBM Plex Sans / Noto Sans Bengali / IBM Plex Mono; existing
  sizes only (22px page title, 13px uppercase panel titles, 15px body,
  12.5–13.5px secondary). Numbers use the `num` utility.
- Containers: `Panel` (hairline border, no shadow). Shadows only for floating
  layers (dialog, menu, toast). Radii 3/5/6 px.
- Status is a `Status`/`Badge` with a dot and text — never colour alone.
- Phones: tables become cards (`DataTable` does this), dialogs become bottom
  sheets, account area uses bottom tabs (≤ 5).
- Charts: Recharts in `ink`/`line-strong` (+ semantic tones for state);
  label axes and units; show "no data" honestly.
- Motion: only functional (spinners, hover colour). No entrance animations.

## Accessibility requirements
- Every control has a visible or translated accessible label; focus visible;
  keyboard reachable (row links, menus, dialogs via Radix).
- Contrast ≥ WCAG AA in both themes; check `muted` text on `surface-2`.
- Errors announced (`role="alert"`), toasts in `aria-live`.
- Touch targets ≥ 40 px on phones; respect safe-area insets.

## Quality checklist
- [ ] No raw hex / Tailwind palette colours, no gradients, glass or emoji
- [ ] No fake, placeholder or trend metrics without API backing
- [ ] Loading, empty, error, forbidden and phone states designed
- [ ] Copy in en and bn; fits Bangla text length
- [ ] Reuses `web/src/ui`; any new component justified and generic

## Validation
Review screenshots at desktop and phone sizes in both themes; run the
Playwright suite (`cd web && npm run e2e` against a running stack) which also
fails on console errors and CSP violations.

## Common mistakes
- Copying another product's look (Stripe/Vercel styling) instead of the
  existing language — references are for hierarchy and density only.
- Decorative stat cards with numbers the API cannot provide.
- New one-off font sizes, colours or radii.
- Designing desktop only.
