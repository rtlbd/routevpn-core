import type { Page } from "@playwright/test";

/**
 * Console errors that are not the dashboard's.
 * - Cross-Origin-Opener-Policy: Chrome cannot use it at an HTTP origin other
 *   than localhost, such as CI's http://nginx:8080.
 * - 429: every browser of a run has one IP address, so together they can
 *   pass the edge's limit. The browser logs that although the dashboard
 *   reads again (retryQuery); a page that did not recover fails its own
 *   assertions.
 */
const NOT_OURS = /Cross-Origin-Opener-Policy header has been ignored|Failed to load resource: the server responded with a status of 429/;

/** Collects console errors, page errors and CSP violations of a page. */
export function watchProblems(page: Page, problems: string[] = [], ignore?: RegExp): string[] {
  page.on("pageerror", (e) => problems.push(String(e)));
  page.on("console", (m) => {
    if (m.type() === "error" && !NOT_OURS.test(m.text()) && !ignore?.test(m.text())) problems.push(m.text());
  });
  return problems;
}
