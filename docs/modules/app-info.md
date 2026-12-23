# App Links and Texts

- **Status:** Implemented in the Core: the table and its seeded record,
  the admin API, the links and texts in `GET /api/v1/app/config`, and the
  dashboard page `/admin/app-info`. The Android app reads them from
  `app/config`.
- **Code:** `internal/appinfo` (`Service`, `Normalize`, `Load`), wired in
  `internal/app/api`. The handlers are in
  `internal/app/api/v1/appinfo_handlers.go` and `app_handlers.go`.
- **Design:**
  [ADR-0038](../architecture/architecture-decisions/0038-app-info-for-mobile-apps.md);
  the login screen's notice and banner:
  [ADR-0050](../architecture/architecture-decisions/0050-login-screen-notice-and-banner.md).
- **Purpose:** The mobile apps show links (renew, support, FAQ, privacy
  policy, terms, website) and texts (a tagline in English and Bengali, the
  company name). Administrators change them in the Core, and every app
  shows the new values the next time it asks, without a release.

## Data

| Table | What |
|---|---|
| `app_info` | One row, `default`: six links, two taglines, the company, the login screen's notice and banner, `generation`, `updated_at`, `updated_by` |

Migration 00037 seeds the row with generation 1 and the company
`Route Technologies`; every other value starts `NULL` (not set). The
application role may read and update the row, but neither insert nor
delete rows, so the record always exists. Details:
[schema reference, 00037](../database/schema-reference.md#00037_app_info).

## API

| Endpoint | Who | What |
|---|---|---|
| `GET /api/v1/app/config?platform=android` | anyone | the build numbers (settings), `links`, `about` and `login` |
| `GET /api/v1/admin/app-info` | `app:read` | `links`, `about`, `login`, `generation`, `updated_at`, `updated_by` |
| `PUT /api/v1/admin/app-info` | `app:write` | replaces every link and text; `login` too, if sent |

Every key of `links` (`renew`, `support`, `faq`, `privacy`, `terms`,
`website`) and of `about` (`tagline.en`, `tagline.bn`, `company`) is
always present; a value not set is `null`. Examples:
[endpoint reference](../api/endpoint-reference.md#mobile-app-builds-links-and-texts-adr-0038).

`app/config` reads the record on every request with one primary-key read
(`appinfo.Load`), bounded to 2 seconds (`appInfoReadTimeout` in
`app_handlers.go`), so a stalled database or an exhausted connection pool
cannot hold the update check until the request deadline
(`HTTP_REQUEST_TIMEOUT`, 20 s by default, as long as the Android app
waits). If the read fails or takes longer (a database error), it still
answers 200 with the version fields and `links`, `about` and `login`
themselves `null` (not objects of nulls), and logs the error at `WARN` (degraded but
handled) without any stored value; nothing is logged when the client went
away before the read finished. A missing record (only possible if an
operator deleted it by hand) gives the same null blocks, without a log
entry. A null block means "not available now", a null member inside a
block means "not set": the Android app keeps its stored copy for the
first and hides the entry for the second.

## The login screen's notice and banner

`login.notice` is a thin line at the top of the app's login screen
(maintenance, an outage); `login.banner` is a card above the version (an
offer, news). Each is `null` or an object; `appinfo.Login` in
`internal/appinfo/login.go`.

| Member | Rule |
|---|---|
| `notice.text` | `en` and `bn`, at least one; as a tagline, at most 60 code points |
| `banner.title` | `en` and `bn`, at least one; at most 30 code points |
| `banner.text` | `en` and `bn`, optional; at most 60 code points |
| `banner.style` | `offer` (green) or `news` (blue) |
| `banner.icon` | `tag`, `moon`, `flag` or `null` |
| `banner.country_code` | two letters, stored in upper case; required with `flag`, refused without it |
| `*.url` | a link, as `links.*`; `null`: a tap does nothing |
| `*.ends_at` | RFC 3339, kept to the second; `null`: no end. The past is accepted |

`app/config` serves `null` for one that has ended (`Login.At`); the admin
API still returns it. The app checks `ends_at` against its own clock as
well, for the copy it stored. It shows the other language when its own is
not set, treats a style it does not know as `news` and an icon it does not
know as none: a new style or icon needs an app release to look right, not
to be safe.

`PUT` keeps the stored notice and banner when the body has no `login`
(`SaveRequest.KeepLogin`): clients written before ADR-0050 do not send it.
The audit entry names them as `login.notice` and `login.banner`.

## Validation

`appinfo.Normalize` is the Core's implementation; the handler calls it to
report every invalid field at once, and the service calls it again before
saving. The Android app checks what it is served again, with its own
implementation of the same rules (`AppInfoParser` for trimming and texts,
`LinkRule` for links, in `ui/src/main/java/org/amnezia/awg/appinfo/` of
`routevpn-android`), and hides an entry that fails them. The rules are the
same on both sides: the app refuses an upper-case `HTTPS://` and invalid
percent escapes such as `%zz` in the path or fragment, as the Core does,
and does not use a URL library, because OkHttp and Android's `Uri` read
some links differently from Go. The shared cases are in
`internal/appinfo/validate_test.go` and, in the app,
`ui/src/test/java/org/amnezia/awg/appinfo/LinkRuleTest.kt` (the vectors of
`TestCheckLink`, and the URL and IP address cases) and
`AppInfoParserTest.kt` (trimming, texts, more links); a case added on one
side belongs on the other. If the two ever differ, the direction matters:
**everything the Core accepts must pass the app's checks**, or the Core
reports a value as saved that the app silently hides. **Change both
together**, and never make the Core more lenient than the app.

Every value is trimmed (Unicode white space). Empty, or `null`, means not
set. Otherwise:

| Field | Rule |
|---|---|
| `links.*` | starts with `https://` (lower case); only printable ASCII (`0x21`–`0x7E`: no spaces, no control characters, nothing non-ASCII: percent-encode it, write an internationalised host in its `xn--` form) and no backslash (`\`); parses as a URL with a host and no user name or password; the host is an IPv6 address in brackets (no zone), an IPv4 address (`a.b.c.d`), or dot-separated labels of 1–63 letters, digits, `-` and `_` (at most 253 bytes, no empty label, so no trailing dot, not percent-encoded) whose last label is not a number; a port, if any, is from 1 to 65535 (`https://host:/`, an empty port, means the default); at most 2048 bytes |
| `about.tagline.en`, `about.tagline.bn` | valid UTF-8; one line (no `\n`, `\r`, U+0085, U+2028, U+2029); no character of the Unicode categories Cc (control) or Cf (format) except U+200C (zero-width non-joiner) and U+200D (zero-width joiner), which Bengali needs; at most 160 code points |
| `about.company` | as a tagline, at most 100 code points |

Failures are 422 `validation_failed` with one `details` entry per field,
named as above (`links.privacy`, `about.tagline.bn`). A body without a
member (send `null` for a value not set), with a member of the wrong type
or with an unknown member is also 422. The CHECK constraints of migration
00037 repeat the essentials (https prefix, printable ASCII, lengths, no
control characters or line breaks) as a second guard.

Rejecting Cf characters other than the joiners keeps out invisible text
and bidirectional overrides (U+202E) that could make a text read
differently from what is stored. Requiring printable ASCII in links, and a
host that is not percent-encoded, keeps out look-alike (homograph) host
names that are not visibly punycode. The host and port rules make sure a
saved link is one the app, the dashboard and browsers can all open. Go's
URL parser alone accepts, among others, the ports `0` and `99999`, a
backslash, empty labels (`a..b`), `[v1.x]`, `a%25b` and `1.2.3.4.5`, which
browsers and other URL parsers refuse or read differently (a browser reads
a backslash as `/`); a host of plain letters, digits, `-` and `_` is read
the same way by all of them.

## Saving

`PUT /api/v1/admin/app-info` sends every value and `base_generation`, the
`generation` the edit started from. In one transaction, serialised by an
advisory lock (`hashtext('app_info')`), `Service.Save`:

1. reads the record; if `base_generation` is not its `generation`, the
   answer is 409 `conflict` and nothing is written (two administrators
   cannot overwrite each other unknowingly);
2. compares the normalised values with the stored ones; if nothing
   differs, it answers 200 with the record as it is: no new generation,
   no audit entry;
3. otherwise stores the values with `generation + 1`, `updated_at = now()`
   and `updated_by` = the caller (the `UPDATE` also requires the old
   generation, as a second guard);
4. audits `admin.app_info_changed`, target `app_info` / `default`, with
   `generation` (the new one) and `fields`, the names of the changed
   fields in API order.

The audit entry names the fields but does not hold the old and new
values. The values are public, but six links of up to 2048 bytes, old and
new, can exceed the audit log's 16 KiB metadata limit (`audit.Record` and
`audit_logs_metadata_size`); a save must never fail because of its audit
entry.

## The dashboard page

`/admin/app-info` (`web/src/pages/admin/AppInfo.tsx`) is in the admin menu
for staff with `app:read`.
- **View.** The six links (each opens in a new tab; only an `https://`
  value is ever made a link), the English and Bangla taglines and the
  company. A value not set reads "Not set (hidden in the app)". Below:
  the generation, when it changed and by whom (short user ID). A note
  says that the values are public and shown in the mobile app.
- **Edit** (only with `app:write`; without it the page says the values
  are read-only). A dialog with every value; empty means not set. Text
  fields count Unicode code points, as the Core does. Save is enabled
  only when a stored value would change, and sends `base_generation`.
- **Login screen.** The notice and the banner with "Showing", until when,
  or "Ended". Their own dialog (`AppLogin.tsx`) sends the links and texts
  back as it read them; the dialog above does not send `login`. Emptying
  the texts, the link and the end time removes one. End times are entered
  in the browser's time zone.
- **422:** each error shows under its field (`links.privacy`,
  `about.tagline.bn`, ...).
- **409:** the dialog loads the newer values into the form and says
  that the edit was not saved and must be made again; the next save
  starts from the new generation.
- The Core is the only validator: the page does not repeat the rules
  (`web/src/lib/appinfo.ts` only trims and turns empty values into
  `null`).

## Security

A link the apps open is a phishing risk if it is changed by the wrong
person: every app would send customers to it. Mitigations:
- `app:write` is held only by `superadmin` and `admin` (not `support`),
  and every admin endpoint requires two-factor authentication;
- every change is audited with who made it and which fields changed;
- links must be `https://`, printable ASCII (no homograph hosts), without
  credentials;
- texts cannot carry control, bidirectional or invisible format
  characters.

The values are public: they are not secrets and may be logged by name,
but the service logs only the generation and the changed field names.

## Operations

- **Changing a value:** the dashboard page `/admin/app-info` (see
  [The dashboard page](#the-dashboard-page)), or
  `PUT /api/v1/admin/app-info`. There is no environment variable for
  these values ([configuration](../operations/configuration.md)).
- **The record is missing** (someone deleted it as the database owner):
  `app/config` serves nulls and the admin endpoints answer 500 (logged as
  `appinfo: the "default" record is missing`). Restore it as the owner:
  `INSERT INTO app_info (name, generation, company) VALUES ('default', 1, 'Route Technologies');`
  then set the values again with the API.

## Tests

- `internal/appinfo/validate_test.go`: links (http, upper-case scheme,
  user and password, spaces, non-ASCII, backslashes, ports 0, 1, 65535,
  65536 and 99999, IPv4 and IPv6 hosts, empty, long and numeric labels,
  punctuation and percent-encoding in the host, bad percent escapes in
  the path and fragment but not the query, `?` and `#` splitting the
  link, 2048 and 2049 bytes) and texts (Bengali with ZWJ and ZWNJ, 160
  and 161 code points, also in emoji, newline and other line breaks, C0
  and C1 controls, format characters, invalid UTF-8), trimming (Unicode
  white space, not U+001C to U+001F), every field reported, changed-field
  detection. It holds every link and text case of the app's
  `LinkRuleTest` and `AppInfoParserTest`, with the same expected results
  (see [Validation](#validation)).
- `internal/appinfo/appinfo_db_test.go` (database): the seeded record,
  permissions, saving, the stale check, the no-op save, the audit entry,
  concurrent saves (one wins), and the missing record.
- `internal/appinfo/login_test.go`: every rule of the notice and the
  banner by field, trimming, the end time, change detection.
- `migrations/app_info_test.go`: the seed, the grants, and the CHECKs.
- `internal/app/api/app_info_integration_test.go`: 401, 403 (customer,
  `support`, a role with `app:read` only), 422 field errors, 409, the
  no-op save, the audit metadata, the exact key sets of `app/config` and
  of the admin view, and `app/config` when the record cannot be read, is
  locked (the 2-second bound), or is missing, and when the client went
  away (nulls; a `WARN` log without values, none for a missing record or
  a client that went away).
- `web/src/lib/appinfo.test.ts`: the form to body mapping (trim, empty
  to `null`, every member present), change detection, code-point counts,
  and that only `https://` values become links.
- `web/src/pages/admin/AppInfo.test.tsx` (mocked API): the read-only view
  with `app:read`, a 422 shown under its field, and a 409 that reloads
  the newer values and saves on top of their generation.
