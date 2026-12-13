# ADR-0038: The links and texts the mobile apps show are stored in the Core

- **Status:** Accepted
- **Date:** 2026-12-13

## Context

The Android app shows links and short texts besides the VPN itself:
- where to renew or buy a plan, support, the FAQ, the privacy policy, the
  terms of service and the website;
- a one-line tagline, in English and Bengali (the two languages the app
  ships), and the company name.

These change more often than the app is released: a new support page, a
new payment page for renewals, a corrected privacy policy URL, a
campaign tagline. Built into the app, every such change would need a
release, a store review and users updating; old builds would keep
showing stale or dead links for months. The app already asks
`GET /api/v1/app/config` (public) before anyone signs in, to learn which
builds the Core supports.

A link the app opens is also a phishing vector: whoever can change it
can send every customer to a page of their choosing. Whatever holds the
values must be controlled and attributable.

## Decision

**B: one record in the database, changed by administrators through the
admin API, served in `app/config`.**

- **Storage.** A table `app_info` with typed, nullable columns (six links,
  two taglines, the company), a `generation`, `updated_at` and
  `updated_by`. One row, `default`, seeded by the migration (generation 1,
  company `Route Technologies`, everything else not set). The application
  role can read and update it, never insert or delete
  ([ADR-0022](0022-least-privilege-database-roles.md)), so the record
  always exists. Named CHECK constraints repeat the essential rules.
- **Serving.** `GET /api/v1/app/config` always returns `links` and
  `about` with every key; `null` means not set, and the app hides that
  entry. The record is read on every request (one primary-key read,
  bounded to 2 seconds so that a stalled database cannot hold the
  answer until the request deadline, which is as long as the app waits).
  If the read fails or times out, the endpoint still answers with the
  version fields, with `links` and `about` themselves `null` ("not
  available now", unlike a `null` member, which means "not set", so the
  apps keep their stored copy), and logs a warning: the update check must
  not depend on this record.
- **Changing.** `GET` and `PUT /api/v1/admin/app-info`, with new
  permissions `app:read` and `app:write`, granted to `superadmin` and
  `admin` only. `PUT` replaces every value and carries `base_generation`:
  a save from an older generation is refused (409), as for the VPN
  engine settings ([ADR-0035](0035-core-managed-engine-settings.md)).
  Saving the current values again changes nothing.
- **Validation**, in the Core when saving and in the app when showing,
  with the same rules, implemented on each side and kept in step by test
  cases both sides share ([app-info.md](../../modules/app-info.md#validation));
  if they ever differ, the Core may be stricter than the app, never more
  lenient, so that the app never hides a value the Core saved: values are
  trimmed, empty means not set; a link is an absolute `https://` URL
  without user name or password, in printable ASCII without a backslash,
  at most 2048 bytes, whose host is a domain name (labels of letters,
  digits, `-` and `_`) or an IP address and whose port, if any, is from 1
  to 65535; a text is one line of valid UTF-8 without control or format
  characters except the zero-width joiner and non-joiner Bengali needs,
  at most 160 code points (tagline) or 100 (company).
- **Audit.** Every change is audited as `admin.app_info_changed` with the
  new generation and the names of the changed fields, in the same
  transaction. The old and new values are not recorded: they are public,
  but six links of up to 2048 bytes, old and new, can exceed the audit
  log's 16 KiB metadata limit, and a save must not fail because of its
  audit entry.

## Consequences

- Links and texts change without an app release; every app sees a change
  the next time it asks `app/config`.
- **Phishing risk**, accepted with mitigations:
  - only `superadmin` and `admin` hold `app:write` (not `support`), and
    every admin endpoint requires two-factor authentication;
  - every change is audited with its author and the changed fields;
  - links must be `https://`, in printable ASCII (an internationalised
    host only in its visible `xn--` form, so no look-alike hosts), and
    carry no credentials;
  - texts cannot carry control, bidirectional-override or invisible
    format characters.
- A compromised `app:write` account still reaches every app until the
  value is corrected; the audit entry shows which fields changed, not to
  what (see above). Known limitation.
- `app/config` now reads the database on every request. It is one
  primary-key read of one row; no cache is added. A database failure
  degrades the answer (nulls) instead of failing it.
- One set for every app and platform; taglines only in English and
  Bengali. More languages or per-platform values need new columns (or
  rows: the table is keyed by name).
- The dashboard has an admin page, `/admin/app-info`: read-only with
  `app:read`, editable with `app:write`.

## Alternatives considered

- **Environment variables, like `APP_ANDROID_*`.** Each change would need
  an operator, a configuration change and a restart of the API; it would
  not be attributable to an administrator or audited, and it would not
  be visible in the dashboard. The build numbers stay settings: they
  change with a release, which already goes through deployment.
- **Values built into the app.** Rejected: every change needs a release,
  and old builds keep stale links (the problem this decision solves).
- **A generic key-value settings table.** Rejected: typed columns let the
  database enforce each value's rules (CHECKs), the API stays a closed
  schema, and there is no second use for a generic store yet.
- **Recording old and new values in the audit entry.** Rejected for now:
  they can exceed the audit metadata limit. A history table could keep
  them if operators need to recover past values.
