import { defineConfig, devices } from "@playwright/test";

/*
 * End-to-end tests of the built dashboard served by nginx from the compose
 * stack (docker compose up), so the CSP and cookie handling are the real ones.
 *   ROUTEVPN_WEB_URL   the edge, default http://127.0.0.1:8080
 *   ROUTEVPN_MAIL_URL  Mailpit's API, default http://127.0.0.1:8025
 */
const baseURL = process.env.ROUTEVPN_WEB_URL ?? "http://127.0.0.1:8080";
const origin = new URL(baseURL);
// Production serves the dashboard over HTTPS, a secure context. CI reaches
// Nginx as http://nginx:8080, which browsers do not count as secure (only
// HTTPS and localhost are): without this, secure-context features such as
// the Web Locks API and Cross-Origin-Opener-Policy would be off.
const secureOrigin = ["localhost", "127.0.0.1", "[::1]"].includes(origin.hostname) || origin.protocol === "https:"
  ? []
  : [`--unsafely-treat-insecure-origin-as-secure=${origin.origin}`];

export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  fullyParallel: true,
  // One at a time in CI: Nginx limits requests per address, and tests side by
  // side share one. A form that is refused is not sent again by itself.
  workers: process.env.CI ? 1 : undefined,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: {
    baseURL,
    launchOptions: { args: secureOrigin },
    locale: "en-GB",
    trace: "off",
  },
  projects: [
    { name: "desktop", use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 820 } } },
    // Phone layout (bottom tabs, cards instead of tables) in Chromium.
    { name: "phone", use: { ...devices["iPhone 13"], browserName: "chromium", defaultBrowserType: "chromium" } },
  ],
});
