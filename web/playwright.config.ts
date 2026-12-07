import { defineConfig, devices } from "@playwright/test";

/*
 * End-to-end tests of the built dashboard served by nginx from the compose
 * stack (docker compose up), so the CSP and cookie handling are the real ones.
 *   ROUTEVPN_WEB_URL   the edge, default http://127.0.0.1:8080
 *   ROUTEVPN_MAIL_URL  Mailpit's API, default http://127.0.0.1:8025
 */
export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: {
    baseURL: process.env.ROUTEVPN_WEB_URL ?? "http://127.0.0.1:8080",
    locale: "en-GB",
    trace: "off",
  },
  projects: [
    { name: "desktop", use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 820 } } },
    // Phone layout (bottom tabs, cards instead of tables) in Chromium.
    { name: "phone", use: { ...devices["iPhone 13"], browserName: "chromium", defaultBrowserType: "chromium" } },
  ],
});
