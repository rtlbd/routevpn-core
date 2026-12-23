# ADR-0050: A notice and a banner on the apps' login screen

- **Status:** Accepted
- **Date:** 2026-12-23
- **Migration:** `00071_app_login_notices`

## Context

The owner wants the Android app's login screen to show two things that
change more often than the app is released: a thin line at the top for
urgent news (maintenance tonight, an outage) and a card above the version
for an offer or news (an Eid discount, a new location).

[ADR-0038](0038-app-info-for-mobile-apps.md) already keeps the app's links
and texts in one record that administrators change and that
`GET /api/v1/app/config` serves before anyone signs in, with the
permissions, the audit entry, the stale check and the link and text rules
this needs too.

## Decision

- **Storage:** nullable columns on the `app_info` record, with CHECKs. A
  notice exists when it has a text, a banner when it has a style.
- **Content.** Both have an optional `https://` link and an optional end
  time (`ends_at`), and texts in English and Bengali, at least one of
  them. A notice is one text (60 characters). A banner has a title (30),
  a line below it (60), a `style` (`offer` green, `news` blue) and an
  `icon` (`tag`, `moon`, the `flag` of a country, or none).
- **The app draws the banner itself.** The Core serves no picture and no
  picture URL: nothing is downloaded on the login screen, no third party
  sees who opens it, both languages work, and it scales with the phone's
  font size.
- **Serving.** `app/config` gets `login` with `notice` and `banner`, each
  `null` when there is none or it has ended; `login` itself is `null` when
  the record cannot be read, like `links` and `about`, so the app keeps its
  stored copy. The app checks `ends_at` too, so a stored copy ends offline.
- **Changing.** `PUT /api/v1/admin/app-info` takes an **optional** `login`:
  left out, the stored notice and banner stay. Making it required would
  break clients written before it (v1 is additive only). An end in the
  past is accepted, so that what has ended can still be saved and edited.
- **Dashboard.** `/admin/app-info` shows both and edits them in their own
  dialog, which sends the links and texts back as it read them; the
  existing dialog does not send `login`.

## Consequences

- Announcements need no app release, and one with an end time disappears
  by itself.
- `app/config` reads the same single row as before.
- The phishing risk of ADR-0038 now includes a text on the screen where
  customers type their password. The same mitigations hold: `app:write`
  only for `superadmin` and `admin`, two-factor authentication, an audit
  entry (`login.notice`, `login.banner` in `fields`), `https://` links
  without look-alike hosts, no invisible or bidirectional characters.
- A phone with a wrong clock may hide a stored notice early or late; an
  answer from the Core corrects it, because the Core drops what has ended.
- One notice and one banner at a time, for every app and country. No start
  time: publish when it should appear.

## Alternatives considered

- **An advertising SDK (AdMob).** Rejected: its policy forbids ads on
  login screens, it adds megabytes, and it tracks users of a VPN app.
- **A picture uploaded or linked by administrators.** Rejected: storage or
  a third-party host, a download before sign-in, text that does not
  translate or scale, and an image loader in the app.
- **A separate table and endpoint.** Rejected: a second read in every
  `app/config` answer, and the same permissions, audit and stale check
  again, for one record that the same people edit.
