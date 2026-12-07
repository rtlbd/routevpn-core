# ADR-0029: A web dashboard served from the same origin, with the refresh token in a cookie

- **Status:** Accepted
- **Date:** 2026-12-07

## Context

The Core had no user interface. Customers, resellers and staff need one in
a browser, and it must work on phones. The API returns the refresh token
(30 days, rotating) in the JSON body: right for the Android app, which keeps
it in the Keystore, but a browser has no equivalent. A token in
`localStorage` or `sessionStorage` is readable by any script that runs on
the page, so one XSS flaw would hand out month-long sessions, staff
sessions included.

## Decision

1. **One single-page application in `web/`** (React, TypeScript, Vite),
   with three areas: `/app` (customers), `/reseller` and `/admin`. Areas and
   actions are shown from `GET /api/v1/profile` (`permissions`) and the
   reseller record; the API remains the only authority. The production
   build is static files, served by the existing Nginx **from the same
   origin as the API**, so CORS stays off and credentials are never allowed
   cross-origin.
2. **Web token transport.** A request carrying `X-Token-Transport: cookie`
   to `login`, `mfa/verify` or `refresh` receives the refresh token in a
   cookie and an empty `refresh_token` in the body:
   - name `__Secure-routevpn_refresh` (`routevpn_refresh` when
     `APP_ENV` is `development` or `test`, which serve plain HTTP);
   - `HttpOnly`, `Secure` (outside development), `SameSite=Strict`,
     `Path=/api/v1/auth`, `Max-Age` up to the token's expiry.

   `refresh` reads the cookie when the body has no token and the header is
   present; a failed refresh and `logout` clear it. The access token
   (15 minutes) stays in memory only. Rotation and reuse detection are
   unchanged: the cookie only carries the same token.
3. **CSRF.** The cookie is only honoured with the custom header, which a
   cross-site form cannot send and a cross-site `fetch` cannot send without
   a CORS preflight that the API refuses; and `SameSite=Strict` keeps the
   browser from attaching it cross-site at all. Every other endpoint
   authenticates with the bearer header only.

## Consequences

- An XSS flaw can still act while the page is open, but cannot carry the
  refresh token away. The SPA's Content-Security-Policy (no inline scripts,
  `connect-src 'self'`) is part of this design.
- Clients that do not send the header (Android) behave exactly as before.
- Several tabs share one cookie: the SPA serialises refreshes per tab, and
  the API's 2-second reuse grace covers two tabs refreshing together.
- The web app must be deployed on the API's origin. A separate origin would
  need credentialed CORS, which this ADR does not allow.

## Alternatives considered

- **Refresh token in `localStorage`.** Rejected: readable by injected
  scripts.
- **A backend-for-frontend service** holding tokens server-side. Rejected
  for now: another service to run and secure for the same result, since the
  API can set the cookie itself.
- **Separate apps per audience.** Rejected: three builds and three sign-in
  flows for one set of users; code splitting keeps admin code off customer
  devices.
