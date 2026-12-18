import { expect, test, type Page } from "@playwright/test";

const MAIL = process.env.ROUTEVPN_MAIL_URL ?? "http://127.0.0.1:8025";
const PASSWORD = "e2e dashboard passphrase";

/** Fails the test on console errors, page errors and CSP violations. */
function watch(page: Page) {
  const problems: string[] = [];
  page.on("console", (m) => {
    // A refresh attempt without a session answers 401/422: expected, not a fault.
    if (m.type() === "error" && !/status of (401|422)/.test(m.text())) problems.push(m.text());
  });
  page.on("pageerror", (e) => problems.push(String(e)));
  return problems;
}

async function mailLink(to: string, path: string): Promise<string> {
  for (let i = 0; i < 60; i++) {
    const s = (await (await fetch(`${MAIL}/api/v1/search?query=${encodeURIComponent("to:" + to)}`)).json()) as { messages?: { ID: string }[] };
    for (const m of s.messages ?? []) {
      const full = (await (await fetch(`${MAIL}/api/v1/message/${m.ID}`)).json()) as { Text: string };
      const token = full.Text.match(/token=([A-Za-z0-9_-]{20,})/)?.[1];
      if (token) return `${path}?token=${token}`;
    }
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error(`no email for ${to}`);
}

test("a customer registers, confirms the email, signs in and stays signed in", async ({ page }, info) => {
  const problems = watch(page);
  const email = `web-e2e-${info.project.name}-${Date.now()}@example.com`;

  await page.goto("/register");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page.getByRole("heading", { name: "Check your inbox" })).toBeVisible();

  // The token leaves the address bar once the page has read it.
  await page.goto(await mailLink(email, "/verify-email"));
  await expect(page.getByRole("heading", { name: "Email confirmed" })).toBeVisible();
  expect(page.url()).not.toContain("token=");

  await page.goto("/login");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL("**/app");
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();

  // The refresh token is an HttpOnly cookie that scripts cannot read.
  const cookies = await page.context().cookies();
  const refresh = cookies.find((c) => c.name.endsWith("routevpn_refresh"));
  expect(refresh?.httpOnly).toBe(true);
  expect(refresh?.path).toBe("/api/v1/auth");
  expect(await page.evaluate(() => document.cookie)).not.toContain("routevpn_refresh");

  // On a phone the menu is a modal drawer: it traps focus, closes on Escape
  // and hands focus back to the button that opened it.
  if (info.project.name === "phone") {
    const menu = page.getByRole("button", { name: "Open menu" });
    await menu.click();
    const drawer = page.getByRole("dialog", { name: "Main menu" });
    await expect(drawer).toBeVisible();
    await expect(drawer.getByRole("navigation", { name: "Main menu" })).toBeVisible();
    await page.keyboard.press("Tab");
    expect(await drawer.evaluate((d) => d.contains(document.activeElement))).toBe(true);
    await page.keyboard.press("Escape");
    await expect(drawer).toBeHidden();
    await expect(menu).toBeFocused();
    // Following a link closes it.
    await menu.click();
    await drawer.getByRole("link", { name: "Plans" }).click();
    await expect(page).toHaveURL(/\/app\/plans$/);
    await expect(drawer).toBeHidden();
  }

  // A full reload resumes the session from the cookie.
  await page.goto("/app/devices");
  await expect(page).toHaveURL(/\/app\/devices$/);
  await page.reload();
  await expect(page).toHaveURL(/\/app\/devices$/);

  // Staff pages are refused to a customer.
  await page.goto("/admin");
  await expect(page).not.toHaveURL(/\/admin\/users/);

  expect(problems).toEqual([]);
});

test("the sign-in page works in Bangla and on a phone", async ({ page }) => {
  const problems = watch(page);
  await page.addInitScript(() => localStorage.setItem("routevpn.lang", "bn"));
  await page.goto("/login");
  await expect(page.getByRole("button", { name: "সাইন ইন" })).toBeVisible();
  // Nothing overflows sideways at phone width.
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
  expect(problems).toEqual([]);
});

test("unknown paths load the app, and API paths stay JSON", async ({ page, request }) => {
  const res = await page.goto("/some/old/link");
  expect(res?.headers()["content-security-policy"]).toContain("script-src 'self'");
  await page.waitForURL(/\/(login|app)?$/);
  const api = await request.get("/api/v1/does-not-exist");
  expect(api.status()).toBe(404);
  expect((await api.json()).error.code).toBe("not_found");
});
