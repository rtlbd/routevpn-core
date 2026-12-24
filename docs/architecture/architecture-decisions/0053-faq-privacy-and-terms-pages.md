# ADR-0053: The FAQ, privacy policy and terms are stored in the Core

- **Status:** Accepted
- **Date:** 2026-12-24
- **Migration:** `00075_app_pages`

## Context

The app's menu opened the FAQ, the privacy policy and the terms in a
browser, at links an administrator sets
([ADR-0038](0038-app-info-for-mobile-apps.md)). Nothing served such pages:
the links pointed at a home page. A reader left the app, needed a
connection, and met prices on the way, which an app from Google Play may
not lead to. Google Play also asks for a privacy policy at a public
address, and the text there and in the app must not differ.

## Decision

- **One text, two readers.** The Core stores the three pages. The app
  draws them itself; the website serves the same texts at `/faq`,
  `/privacy` and `/terms`. The support link stays a link: it leads to a
  person, not to a text.
- **Sections, not a document.** A page is a list of up to 50 sections, each
  a title and a text in English and Bengali. The text is plain, with line
  breaks, and `- ` starts a bullet. No HTML and no Markdown: nothing a
  page holds can run, link or load anything, and the app needs no parser
  for it.
- **A table of three seeded rows**, `app_pages`, with the sections as JSON.
  They are read and written only as a whole, so a table of sections would
  add ordering and joins for nothing. Each page has its own `generation`:
  the privacy policy can be edited while someone else writes the FAQ.
- **The app downloads a page only when it changed.** `app/config` names the
  version of every written page (`pages`); the texts come from
  `GET /api/v1/app/pages/{page}`. The app keeps its copy and shows it
  offline.
- **Older apps open the website's page.** Once a page is written,
  `links.faq`, `links.privacy` and `links.terms` in `app/config` are its
  address on the host the dashboard is served from (the first of
  `WEBAUTHN_RP_ORIGINS`; `PUBLIC_URL` is the API's host, which serves no
  pages). Until then, or without an `https` address, the stored links are
  served as before.
- **Same permissions and rules.** `app:read` and `app:write`, the
  generation check, and an audit entry (`admin.app_page_changed`) with the
  page, the new generation and the number of sections.

## Consequences

- An administrator writes the texts once, in the dashboard, and needs no
  app release. The Core ships no texts: a page is not served, and its row
  in the app is hidden, until somebody writes it.
- The dashboard's Links tab no longer edits the three links. The API still
  accepts them.
- `app/config` reads a second small query on every request, within the same
  two seconds; if either read fails, everything is "not available now".
- The audit log says who changed a page and when, but not the text before:
  a page would not fit its metadata limit. Old versions of a legal text
  must be kept elsewhere.
- The public pages are part of the dashboard, a single-page app: they need
  JavaScript.

## Alternatives considered

- **Links only, to pages on another website.** Rejected: a second system to
  edit, no offline copy, and the app cannot vouch for what is around the
  text.
- **The texts inside the app.** Rejected: every correction would need a
  release, and the website would hold a second copy.
- **The texts in `app/config`.** Rejected: every app start would download
  up to 256 KiB per page to find out that nothing changed.
- **Markdown.** Rejected: links and pictures would come back in, and each
  client would read it a little differently.
