import { createHmac } from "node:crypto";
import { devices, expect, type APIRequestContext, type Page } from "@playwright/test";
import { resellerApi } from "./support/resellerApi";
import { watchProblems } from "./support/console";
import { test } from "./support/test";

/*
 * Reseller onboarding (ADR-0046) as staff and the new reseller see it: a
 * superadmin made with `admin create-superadmin`, without two-factor
 * authentication yet,
 *
 *   ROUTEVPN_E2E_RESELLERS_EMAIL / _PASSWORD
 *
 * turns 2FA on through the API, makes a hidden plan with a default reseller
 * price, and in the browser creates a reseller with a new account, a
 * generated password and an opening deposit, reads the sign-in details from
 * the "Reseller created" window, then finds the reseller with the list's
 * search and filters. The reseller then signs in on a phone WITHOUT
 * two-factor: the reseller area opens (no gate) with the optional offer,
 * which "Later" puts away. Last, the reseller API (support/resellerApi.ts):
 * a key, and the guide's samples run as shown. The account is left with 2FA on: use a new one
 * for each run, and not one another spec signs in with.
 */
const EMAIL = process.env.ROUTEVPN_E2E_RESELLERS_EMAIL ?? "";
const PASSWORD = process.env.ROUTEVPN_E2E_RESELLERS_PASSWORD ?? "";

function base32(s: string): Buffer {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const c of s.replace(/=+$/, "").toUpperCase()) bits += alphabet.indexOf(c).toString(2).padStart(5, "0");
  const out: number[] = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) out.push(parseInt(bits.slice(i, i + 8), 2));
  return Buffer.from(out);
}

/** RFC 6238 code for the 30-second step at `at` (ms). */
function totp(secret: Buffer, at: number): string {
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(at / 30000)));
  const h = createHmac("sha1", secret).update(step).digest();
  const o = h[h.length - 1]! & 0xf;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, "0");
}

async function enableMfa(api: APIRequestContext): Promise<{ secret: Buffer; auth: Record<string, string> }> {
  const login = await api.post("/api/v1/auth/login", { data: { email: EMAIL, password: PASSWORD } });
  expect(login.status(), await login.text()).toBe(200);
  const body = await login.json();
  test.skip(body.data.mfa_required, `${EMAIL} already has 2FA: use a new account`);
  const auth = { Authorization: `Bearer ${body.data.tokens.access_token}` };
  const setup = await (await api.post("/api/v1/profile/2fa/setup", { headers: auth })).json();
  const secret = base32(setup.data.secret);
  const on = await api.post("/api/v1/profile/2fa/enable", { headers: auth, data: { password: PASSWORD, code: totp(secret, Date.now()) } });
  expect(on.status(), await on.text()).toBe(200);
  return { secret, auth };
}

async function signIn(page: Page, secret: Buffer) {
  await page.goto("/login");
  await page.getByLabel("Email").fill(EMAIL);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.getByLabel("Code").fill(totp(secret, Date.now() + 30000));
  await page.getByRole("button", { name: "Verify" }).click();
  await page.waitForURL((u) => !u.pathname.startsWith("/login"));
}

test("staff create a reseller in one step, and the reseller works without two-factor", async ({ browser, page, request }, info) => {
  test.skip(!EMAIL || !PASSWORD, "ROUTEVPN_E2E_RESELLERS_EMAIL / ROUTEVPN_E2E_RESELLERS_PASSWORD are not set");
  test.skip(info.project.name !== "desktop", "one run is enough: it turns on 2FA for the account (the reseller part runs on a phone)");
  test.setTimeout(150_000);
  const problems: string[] = [];
  const watch = (p: Page) => {
    watchProblems(p, problems);
  };
  watch(page);

  const { secret, auth } = await enableMfa(request);
  const stamp = Date.now().toString(36);
  const planName = `E2E reseller ${stamp}`;
  const plan = await request.post("/api/v1/admin/plans", {
    headers: auth,
    data: {
      code: `e2e-res-${stamp}`,
      name: planName,
      public: false,
      duration_days: 30,
      device_limit: 2,
      reseller_prices: [{ currency: "BDT", wholesale_minor: 25000, retail_minor: 30000 }],
    },
  });
  expect(plan.status(), await plan.text()).toBe(201);
  await signIn(page, secret);

  await page.goto("/admin/resellers");
  const counts = page.getByRole("group", { name: "Resellers by status" });
  await expect(counts.getByRole("button", { name: /Total/ })).toHaveAttribute("aria-pressed", "true");

  // One step: a new account, a generated password, an opening deposit.
  await page.getByRole("button", { name: "New reseller" }).first().click();
  const form = page.getByRole("dialog", { name: "New reseller" });
  const email = `web-e2e-reseller-${stamp}@example.com`;
  const shop = `E2E Shop ${stamp}`;
  await expect(form.getByRole("radio", { name: "New account" })).toHaveAttribute("aria-checked", "true");
  await form.getByLabel("Name (optional)").fill("Karim Uddin");
  await form.getByLabel("Email").fill(email);
  await form.getByRole("button", { name: "Generate a password" }).click();
  const password = await form.getByLabel("Password", { exact: true }).inputValue();
  expect(password).toMatch(/^[A-HJ-NP-Za-km-np-z2-9]{16}$/);
  await form.getByLabel("Shop name").fill(shop);
  await form.getByLabel("Currency").selectOption("BDT");
  const preview = form.getByRole("region", { name: /Plans they can sell/ });
  await expect(preview.getByRole("listitem").filter({ hasText: planName })).toContainText("Reseller price");
  await form.getByLabel("Amount (BDT)").fill("5000");
  await form.getByLabel("Reference").fill(`BK-${stamp.toUpperCase()}`);
  await form.getByRole("button", { name: /^Create reseller · .*5,000\.00 deposit$/ }).click();

  const done = page.getByRole("dialog", { name: "Reseller created" });
  await expect(done.getByText(`${shop} is active`, { exact: false })).toBeVisible();
  const details = await done.locator("pre").innerText();
  expect(details).toContain("RouteVPN reseller account");
  expect(details).toContain(`Email: ${email}`);
  expect(details).toContain(`Password: ${password}`);
  expect(details).toMatch(/Sign in: https?:\/\/[^\s]+\/login$/);
  await expect(done.getByText(/Two-factor is optional/)).toBeVisible();
  await page.screenshot({ path: info.outputPath("created.png") });
  await done.getByRole("button", { name: "Close" }).last().click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText(password)).toHaveCount(0);

  // Search (name or e-mail, in the URL), then the counts as filters.
  await page.getByLabel("Search resellers").fill(email);
  await expect(page).toHaveURL(/[?&]q=/);
  const row = page.getByRole("row").filter({ hasText: shop });
  await expect(row).toContainText(email);
  await expect(counts.getByRole("button", { name: /Total/ })).toHaveAttribute("aria-pressed", "false");
  await page.getByRole("button", { name: "Clear filters" }).first().click();
  await expect(page).not.toHaveURL(/[?&]q=/);
  await counts.getByRole("button", { name: /Zero balance/ }).click();
  await expect(page).toHaveURL(/[?&]balance=zero/);
  await expect(counts.getByRole("button", { name: /Zero balance/ })).toHaveAttribute("aria-pressed", "true");
  // The new reseller has money in its wallet, so it is not listed as empty.
  await page.getByLabel("Search resellers").fill(email);
  await expect(page.getByText("No reseller matches these filters.")).toBeVisible();
  await page.getByLabel("Balance").selectOption("");
  await expect(page.getByRole("row").filter({ hasText: shop })).toBeVisible();
  await page.screenshot({ path: info.outputPath("list.png") });

  // The reseller's page shows the address and where each price comes from.
  await page.getByRole("row").filter({ hasText: shop }).click();
  await expect(page.getByRole("heading", { name: shop })).toBeVisible();
  await expect(page.getByText(email).first()).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: planName })).toContainText("Reseller price");

  // The reseller signs in on a phone, without two-factor.
  const ctx = await browser.newContext({ ...devices["iPhone 13"], baseURL: info.project.use.baseURL, locale: "en-GB" });
  const phone = await ctx.newPage();
  watch(phone);
  await phone.goto("/login");
  await phone.getByLabel("Email").fill(email);
  await phone.getByLabel("Password").fill(password);
  await phone.getByRole("button", { name: "Sign in", exact: true }).click();
  await phone.waitForURL((u) => u.pathname.startsWith("/app"));
  await phone.goto("/reseller");
  await expect(phone.getByText("Turn on two-factor authentication first")).toHaveCount(0);
  const offer = phone.getByRole("region", { name: /Turn on two-factor/ });
  await expect(offer).toContainText("(optional)");
  await expect(phone.getByText(/^\D*5,000$/).first()).toBeVisible();
  // The plan with its profit (retail less wholesale: 50).
  await expect(phone.getByRole("row").filter({ hasText: planName }).getByRole("cell").last()).toHaveText(/^\D*50$/);
  await phone.screenshot({ path: info.outputPath("reseller-phone.png") });
  await offer.getByRole("button", { name: "Later" }).click();
  await expect(offer).toHaveCount(0);
  // Put away for this tab, also after moving between pages.
  await phone.getByRole("link", { name: "Customers" }).click();
  await expect(phone.getByRole("region", { name: /Turn on two-factor/ })).toHaveCount(0);
  // Nobody yet, counted by the server; the list in use is in the address.
  await phone.getByRole("button", { name: /^Ending in 7 days/ }).click();
  await expect(phone).toHaveURL(/[?&]term=ending/);
  await expect(phone.getByRole("button", { name: "Ending in 7 days 0" })).toHaveAttribute("aria-pressed", "true");
  await expect(phone.getByText("Nobody's plan ends in the next 7 days.")).toBeVisible();

  await resellerApi({ staff: page, phone, password, stamp, origin: new URL(info.project.use.baseURL!).origin, info });
  await ctx.close();

  expect(problems).toEqual([]);
});
