# ADR-0051: A banner on the apps' main screen

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migration:** `00072_app_home_banner`

## Context

[ADR-0050](0050-login-screen-notice-and-banner.md) gave the login screen a
banner. A customer stays signed in and rarely sees that screen again, so
an offer or news there does not reach them. The owner wants a banner on
the app's main (VPN) screen as well, below the plan.

## Decision

- **A second banner, not a second place for the first.** The two screens
  have different readers: the login screen new visitors ("first month
  free"), the main screen customers ("renew early", "a new location").
  `home.banner` has its own values and its own end time; either can be set
  without the other.
- **The same banner.** Same members, limits, validation and rules as
  `login.banner`, in code too (`appinfo.Banner`), so the app and the
  dashboard draw both alike. As there, the app draws it itself: the Core
  serves no picture and no picture URL.
- **Clicks are not counted.** A tap opens the link and nothing is sent to
  the Core: a VPN service has no reason to record what its customers tap.
  A site that wants to know can put a campaign parameter in the link.
- **Storage.** `home_banner_*` columns with the same CHECKs on the one-row
  `app_info`.
- **API.** `app/config` gets `home` with `banner`, `null` when there is
  none or it has ended; `home` itself is `null` when the record cannot be
  read, so the app keeps its stored copy. `PUT /api/v1/admin/app-info`
  takes an **optional** `home`: left out, the stored banner stays, so a
  client that knows only `login` cannot remove it (v1 is additive only).

## Consequences

- `app/config` still reads one row, and stays public and the same for
  everyone: the main screen's banner can be read without signing in, and
  cannot be aimed at one plan or customer.
- The phishing risk and mitigations of ADR-0038 and ADR-0050 apply
  unchanged; the audit entry names `home.banner`.
- One banner per screen at a time, without a start time.

## Alternatives considered

- **Show the login screen's banner on both screens.** Rejected: an offer
  for new customers would be shown to those who already pay.
- **A list of banners with a `screen` value.** Rejected: a table, an order
  and a second read in `app/config`, for two fixed places.
- **No notice on the main screen.** It gets none: nobody asked for one,
  and `home` can take a `notice` later without breaking clients.
