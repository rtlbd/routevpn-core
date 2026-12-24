# App Links, Texts and Pages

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
  [ADR-0050](../architecture/architecture-decisions/0050-login-screen-notice-and-banner.md);
  the main screen's banner:
  [ADR-0051](../architecture/architecture-decisions/0051-main-screen-banner.md);
  the FAQ, privacy policy and terms:
  [ADR-0053](../architecture/architecture-decisions/0053-faq-privacy-and-terms-pages.md).
- **Purpose:** The mobile apps show links (renew, support, FAQ, privacy
  policy, terms, website) and texts (a tagline in English and Bengali, the
  company name). Administrators change them in the Core, and every app
  shows the new values the next time it asks, without a release.

## Data

| Table | What |
|---|---|
| `app_info` | One row, `default`: six links, two taglines, the company, the login screen's notice and banner, the main screen's banner, `generation`, `updated_at`, `updated_by` |
| `app_pages` | Three rows, `faq`, `privacy` and `terms`: the page's sections, `generation`, `updated_at`, `updated_by` |

Migration 00037 seeds the row with generation 1 and the company
`Route Technologies`; every other value starts `NULL` (not set). The
application role may read and update the row, but neither insert nor
delete rows, so the record always exists. Details:
[schema reference, 00037](../database/schema-reference.md#00037_app_info).

## API

| Endpoint | Who | What |
|---|---|---|
| `GET /api/v1/app/config?platform=android` | anyone | the build numbers (settings), `links`, `about`, `login`, `home` and `pages` |
| `GET /api/v1/admin/app-info` | `app:read` | `links`, `about`, `login`, `home`, `generation`, `updated_at`, `updated_by` |
| `PUT /api/v1/admin/app-info` | `app:write` | replaces every link and text; `login` and `home` too, each if sent |
| `GET /api/v1/app/pages/{page}` | anyone | a written page: `page`, `version`, `updated_at`, `sections`; 404 otherwise |
| `GET /api/v1/admin/app-pages` | `app:read` | the three pages |
| `PUT /api/v1/admin/app-pages/{page}` | `app:write` | replaces the sections of one page |

Every key of `links` (`renew`, `support`, `faq`, `privacy`, `terms`,
`website`) and of `about` (`tagline.en`, `tagline.bn`, `company`) is
always present; a value not set is `null`. Examples:
[endpoint reference](../api/endpoint-reference.md#mobile-app-builds-links-and-texts-adr-0038).

`app/config` reads the record and the pages' versions on every request
with two small reads (`appinfo.Load`, `PageVersions`), together bounded to
2 seconds (`appInfoReadTimeout` in
`app_handlers.go`), so a stalled database or an exhausted connection pool
cannot hold the update check until the request deadline
(`HTTP_REQUEST_TIMEOUT`, 20 s by default, as long as the Android app
waits). If the read fails or takes longer (a database error), it still
answers 200 with the version fields and `links`, `about`, `login`, `home`
and `pages` themselves `null` (not objects of nulls), and logs the error at
`WARN` (degraded but handled) without any stored value; nothing is logged
when the client went away before the read finished. A missing record (only possible if an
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

## The main screen's banner

`home.banner` is a card on the app's main (VPN) screen, below the plan
(ADR-0051; `appinfo.Home` in `internal/appinfo/home.go`). It is stored and
ends apart from `login.banner`: customers see this one, new visitors that
one. Everything above about `login.banner` holds for it: the members and
rules (the same code, `checker.banner`), errors by field
(`home.banner.title.bn`), `null` once it has ended (`Home.At`), and a
`PUT` without `home` keeps it (`SaveRequest.KeepHome`). The audit entry
names it `home.banner`. Taps are not counted.

## Pages

The FAQ, privacy policy and terms (ADR-0053; `internal/appinfo/pages.go`,
`pages_service.go`, `pages_repository.go`; handlers in
`app_pages_handlers.go`). The app shows them itself, and the website shows
the same texts at `/faq`, `/privacy` and `/terms`. A page without sections
is not written: its row in the app is hidden and the public endpoint
answers 404.

| Member | Rule |
|---|---|
| `sections` | at most 50, in display order; at most 256 KiB of text in all |
| `sections[].title` | `en` and `bn`, at least one; one line as a tagline, at most 120 code points |
| `sections[].text` | `en` and `bn`, at least one; several lines, each as a tagline; at most 4000 code points; `\r\n` and `\r` become `\n` |

A line that starts with `- ` is a bullet. Everything else is plain text:
neither the app nor the website reads links or markup in it. The app
applies the same limits (`PageParser`), so raising one needs an app release
first.

- **Versions.** `pages` in `app/config` holds the `generation` of each
  written page. The app fetches a page only when that differs from its
  stored copy, and shows the copy offline.
- **Older apps** open `links.faq`, `links.privacy` and `links.terms` in a
  browser. While a page is written, `app/config` serves its address on the
  website instead of the stored link: the first of `WEBAUTHN_RP_ORIGINS`
  (the dashboard's host; `PUBLIC_URL` is the API's host, which serves no
  pages), if it is `https`.
- **Saving** works as [below](#saving), per page: `base_generation`, 409,
  and no change for the same sections. The `UPDATE` with the old
  generation decides between two savers. Audit: `admin.app_page_changed`,
  target `app_page` / the page, with `generation` and `sections` (their
  number), never the text.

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
- **Tabs.** Links, About, Pages, Login screen and VPN page, one per part of
  the record; the open tab is in the URL (`?tab=login`). A dot marks a screen
  that shows a notice or banner now. Below each tab: when the record last
  changed.
- **Edit** (only with `app:write`; without it the page says the values
  are read-only). Each tab is a form with its own Save, which is enabled
  only when a stored value would change and sends `base_generation`, the
  links and texts (those of the other tabs as it read them) and, on the
  tab of a screen, only that screen's `login` or `home`: the Core keeps
  the other. Empty means not set. Text fields count Unicode code points,
  as the Core does. Leaving a tab with unsaved changes asks first.
- **Login screen and VPN page.** The notice and the banners with
  "Showing", until when, or "Ended", and a preview of the app's screen
  that follows the form in both languages. Remove empties the fields;
  saving then takes it off the app. End times are entered in the browser's
  time zone; a half-typed one is not saved (it would mean "no end").
- **Pages.** One page at a time (`?tab=pages&page=privacy`), saved on its
  own, with a link to its public page once written. Sections open in place
  and move by their grip: dragged with a mouse or a finger, or with the up
  and down arrow keys. A 422 opens the first section it names. The three
  links to these pages are not in the Links tab; a save sends the stored
  ones back.
- **422:** each error shows under its field (`links.privacy`,
  `home.banner.title.bn`, ...).
- **409:** the tab loads the newer values into its form and says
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
  concurrent saves (one wins), the missing record, and that a save with
  only `login` or only `home` keeps the other.
- `internal/appinfo/login_test.go`: every rule of the notice and the
  banner by field, trimming, the end time, change detection.
- `internal/appinfo/home_test.go`: the main screen's banner gives the same
  errors as the login screen's, under its own field names.
- `migrations/app_info_test.go`: the seed, the grants, and the CHECKs.
- `internal/app/api/app_info_integration_test.go`: 401, 403 (customer,
  `support`, a role with `app:read` only), 422 field errors, 409, the
  no-op save, the audit metadata, the login notice and both banners, the
  exact key sets of `app/config` and of the admin view, and `app/config` when the record cannot be read, is
  locked (the 2-second bound), or is missing, and when the client went
  away (nulls; a `WARN` log without values, none for a missing record or
  a client that went away).
- `internal/appinfo/pages_test.go`, `pages_db_test.go` (database): the
  rules by field, line breaks, the size limits; permissions, the stale
  check, the no-op save, taking a page off, concurrent saves.
- `internal/app/api/app_pages_integration_test.go`: 401, 403, 404, 409 and
  422, the public page and `pages` before and after, the links older apps
  get, an audit entry without the text, and `app/config` when the versions
  cannot be read.
- `web/src/lib/textpages.test.ts`, `web/src/pages/admin/AppPages.test.tsx`,
  `web/src/pages/TextPage.test.tsx` (mocked API): the forms, adding,
  moving by drag and by keys, deleting, 409, 422, read-only; the public
  page in both languages, not written, and failing to load.
- `web/src/lib/appinfo.test.ts`, `appscreens.test.ts`: the forms to body
  mapping (trim, empty to `null`, every member present, `login` and `home`
  left out of the common part), code-point counts, and what is shown now.
- `web/src/pages/admin/AppInfo.test.tsx` (mocked API): the tabs, what each
  one sends, the read-only view with `app:read`, a 422 shown under its
  field, a 409 that reloads the newer values and saves on top of their
  generation, the question before leaving, and the preview.
