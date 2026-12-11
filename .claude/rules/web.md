---
paths:
  - "web/**"
---

# Dashboard rules

- Use only tokens and components: colours from `web/src/styles.css`,
  building blocks from `web/src/ui`. No raw hex or Tailwind palette
  colours, gradients, glass, emoji or fake metrics
  (`docs/dashboard/design-system.md`).
- Call the API only through `@/api/client` (`api.*` + `unwrap`) inside
  TanStack Query. `src/api/schema.d.ts` is generated (`npm run gen:api`);
  never edit it by hand.
- Tokens are never stored in `localStorage` or `sessionStorage`. Keep code
  CSP-safe: no inline scripts, remote assets or `dangerouslySetInnerHTML`.
- Every user-facing string goes in both `src/i18n/en.ts` and
  `src/i18n/bn.ts`.
- Every screen works at phone width and has loading, empty and error
  states.
- Before finishing:
  `npm run lint && npm run typecheck && npm test && npm run build && npm run check:api`.
  Load the `dashboard-frontend` and `dashboard-design-system` skills.
