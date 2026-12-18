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
   to `login`, `mfa/verify` or `refresh` (and, since the amendment of
   2026-12-18 to ADR-0031, to `cards/activate`, a card sign-in) receives
   the refresh token in a cookie and an empty `refresh_token` in the body:
   - name `__Secure-routevpn_refresh` (`routevpn_refresh` when
     `APP_ENV` is `development` or `test`, which serve plain HTTP);
   - `HttpOnly`, `Secure` (outside development), `SameSite=Strict`,
     `Path=/api/v1/auth`, `Max-Age` up to the token's expiry.

   `refresh` reads the cookie when the body has no token and the header is
   present; a failed refresh and `logout` clear it. The access token
   (15 minutes) stays in memory only. Rotation and reuse detection are
   unchanged: the cookie only carries the same token, with one exception
   (point 4).
3. **CSRF.** The cookie is only honoured with the custom header, which a
   cross-site form cannot send and a cross-site `fetch` cannot send without
   a CORS preflight that the API refuses; and `SameSite=Strict` keeps the
   browser from attaching it cross-site at all. Every other endpoint
   authenticates with the bearer header only.

4. **An interrupted refresh can be retried.** A browser discards a
   response, `Set-Cookie` included, when the page navigates or reloads
   while the request is in flight. The API has already rotated the token,
   so the cookie still holds the used one and the next page load would be
   signed out. In cookie mode only, a used token presented again within the
   2-second race window is accepted once more **if its successor is still
   unused**: the unused successor is deleted and a new one issued (metric
   result `race_retried`). If the chain has moved on (the successor was
   used), the request fails as before, without revoking the session. A
   token presented after the window is still reuse and revokes the session.
   Clients that send the token in the body keep the strict behaviour.
5. **Serving.** The edge image (`web/Dockerfile`) is the official nginx
   image with the production build at `/usr/share/routevpn-web`; the nginx
   configuration stays in `configs/nginx/` and is mounted as before.
   Releases publish it as `ghcr.io/<owner>/<repo>-web` (ADR-0024
   amendment), deployed by digest through `ROUTEVPN_WEB_IMAGE`.
   `/api/` and `/healthz` go to the API; any other path serves a file or
   `index.html`. The dashboard's responses carry
   `Content-Security-Policy: default-src 'self'; script-src 'self';
   style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self';
   connect-src 'self'; object-src 'none'; base-uri 'none';
   form-action 'self'; frame-ancestors 'none'`, plus `Referrer-Policy:
   no-referrer` (recovery and invitation links carry tokens in the query
   string), `X-Frame-Options: DENY` and HSTS on the TLS site
   (`configs/nginx/web-headers.conf`). `index.html` is revalidated on every
   load; hashed files under `/assets/` are cached for a year.

## Consequences

- An XSS flaw can still act while the page is open, but cannot carry the
  refresh token away. The SPA's Content-Security-Policy (no inline scripts,
  `connect-src 'self'`) is part of this design.
- Clients that do not send the header (Android) behave exactly as before.
- Several tabs share one cookie: the SPA serialises refreshes across tabs
  with the Web Locks API, so a second tab waits and then refreshes with the
  new cookie. Point 4 covers a browser without Web Locks as well as a
  reload in the middle of a refresh.
- Point 4 lets a stolen cookie value be used within 2 seconds of the
  legitimate refresh, which the strict mode refuses. The cookie is
  `HttpOnly` and never in the page, so stealing it needs more than XSS,
  and the legitimate client is then left with an invalid successor and has
  to sign in again, which a user notices.
- `style-src` allows inline styles because React sets `style` attributes
  (meters, chart sizes). Scripts stay `'self'` only; the build emits no
  inline script.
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
