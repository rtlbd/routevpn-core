import { createHmac } from "node:crypto";
import { devices, expect, type APIRequestContext, type Page } from "@playwright/test";
import { watchProblems } from "./support/console";
import { test } from "./support/test";

/*
 * The prepaid wallet (ADR-0054) from the number to the plan: a superadmin
 * made with `admin create-superadmin`, without two-factor authentication yet,
 *
 *   ROUTEVPN_E2E_WALLET_EMAIL / _PASSWORD
 *
 * sets the bKash number on the payments page. A customer sends a top-up from
 * a phone, staff decline it, the customer sends another, staff approve it,
 * a second customer cannot use the same TrxID, and the first buys a plan with
 * the balance and is then short of money to renew it, by hand and by itself
 * (ADR-0055). They switch to a dearer plan for the difference, and to a
 * cheaper one for the next term, and take that back (ADR-0056). The numbers are a setting of the whole stack; nothing else in
 * the suite uses them. The account is left with 2FA on: use a new one for each
 * run, and not one another spec signs in with.
 */
const EMAIL = process.env.ROUTEVPN_E2E_WALLET_EMAIL ?? "";
const PASSWORD = process.env.ROUTEVPN_E2E_WALLET_PASSWORD ?? "";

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

let usedStep = 0;
/** A code for a step not used yet: the API takes each once, and the next step's early. */
async function freshCode(secret: Buffer): Promise<string> {
  const now = () => Math.floor(Date.now() / 30000);
  const step = Math.max(now(), usedStep + 1);
  await expect.poll(now, { timeout: 45_000, intervals: [500] }).toBeGreaterThanOrEqual(step - 1);
  usedStep = step;
  return totp(secret, step * 30000);
}

async function enableMfa(api: APIRequestContext): Promise<{ secret: Buffer; auth: Record<string, string> }> {
  const login = await api.post("/api/v1/auth/login", { data: { email: EMAIL, password: PASSWORD } });
  expect(login.status(), await login.text()).toBe(200);
  const body = await login.json();
  test.skip(body.data.mfa_required, `${EMAIL} already has 2FA: use a new account`);
  const auth = { Authorization: `Bearer ${body.data.tokens.access_token}` };
  const setup = await (await api.post("/api/v1/profile/2fa/setup", { headers: auth })).json();
  const secret = base32(setup.data.secret);
  const on = await api.post("/api/v1/profile/2fa/enable", { headers: auth, data: { password: PASSWORD, code: await freshCode(secret) } });
  expect(on.status(), await on.text()).toBe(200);
  return { secret, auth };
}

async function signIn(page: Page, secret: Buffer) {
  await page.goto("/login");
  await page.getByLabel("Email").fill(EMAIL);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.getByLabel("Code").fill(await freshCode(secret));
  await page.getByRole("button", { name: "Verify" }).click();
  await page.waitForURL((u) => !u.pathname.startsWith("/login"));
}

async function signInCustomer(page: Page, email: string, password: string) {
  await page.goto("/login");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL((u) => u.pathname.startsWith("/app"));
}

test("a customer tops up, staff approve it, and the customer buys a plan", async ({ browser, page, request }, info) => {
  test.skip(!EMAIL || !PASSWORD, "ROUTEVPN_E2E_WALLET_EMAIL / ROUTEVPN_E2E_WALLET_PASSWORD are not set");
  test.skip(info.project.name !== "desktop", "one run is enough: it turns on 2FA for the account");
  test.setTimeout(180_000);
  const problems: string[] = [];
  const watch = (p: Page) => {
    watchProblems(p, problems);
  };
  watch(page);

  const { secret, auth } = await enableMfa(request);
  const stamp = Date.now().toString(36);
  const planName = `E2E wallet ${stamp}`;
  const plan = await request.post("/api/v1/admin/plans", {
    headers: auth,
    data: { code: `e2e-wallet-${stamp}`, name: planName, public: true, duration_days: 30, device_limit: 2, prices: [{ currency: "BDT", amount_minor: 30000 }] },
  });
  expect(plan.status(), await plan.text()).toBe(201);
  const others: string[] = [];
  for (const [name, amount] of [["Big", 33000], ["Small", 15000]] as const) {
    const p = await request.post("/api/v1/admin/plans", {
      headers: auth,
      data: { code: `e2e-wallet-${name.toLowerCase()}-${stamp}`, name: `${name} ${stamp}`, public: true, duration_days: 30, device_limit: 2, prices: [{ currency: "BDT", amount_minor: amount }] },
    });
    expect(p.status(), await p.text()).toBe(201);
    others.push((await p.json()).data.id);
  }
  const email = `web-e2e-wallet-${stamp}@example.com`;
  const password = "e2e dashboard passphrase";
  const made = await request.post("/api/v1/admin/users", { headers: auth, data: { email, password } });
  expect(made.status(), await made.text()).toBe(201);
  const other = `web-e2e-wallet-2-${stamp}@example.com`;
  const made2 = await request.post("/api/v1/admin/users", { headers: auth, data: { email: other, password } });
  expect(made2.status(), await made2.text()).toBe(201);
  await signIn(page, secret);

  // Staff set the number, with their password and an authenticator code.
  await page.goto("/admin/payments");
  await page.getByRole("button", { name: "Top-up numbers" }).click();
  const numbers = page.getByRole("dialog", { name: "Top-up numbers" });
  await numbers.getByLabel("bKash").fill("01712-345678");
  await numbers.getByLabel("Your password").fill(PASSWORD);
  await numbers.getByLabel("Authenticator code").fill(await freshCode(secret));
  await numbers.getByRole("button", { name: "Save" }).click();
  await expect(numbers).toHaveCount(0);

  // The customer, on a phone, has no money and sends a top-up.
  const ctx = await browser.newContext({ ...devices["iPhone 13"], baseURL: info.project.use.baseURL, locale: "en-GB" });
  const phone = await ctx.newPage();
  watch(phone);
  await signInCustomer(phone, email, password);
  const card = phone.getByRole("article").filter({ hasText: planName });
  await phone.goto("/app/plans");
  await card.getByRole("button", { name: "Buy" }).click();
  await phone.getByRole("dialog", { name: "Not enough balance" }).getByRole("button", { name: "Add ৳300" }).click();
  const form = phone.getByRole("dialog", { name: "Add money" });
  await expect(form.getByText("01712-345678")).toBeVisible();
  await expect(form.getByLabel("Amount in taka")).toHaveValue("300");
  await form.getByRole("button", { name: "৳500" }).click();
  const trx = `W${stamp}`.toUpperCase();
  await form.getByLabel("TrxID").fill(`${trx}A`);
  await form.getByRole("button", { name: "Submit" }).click();
  await phone.waitForURL("**/app/billing");
  await expect(phone.getByText("৳500 top-up pending")).toBeVisible();
  await expect(phone.getByTestId("balance")).toHaveText("৳0");
  await phone.screenshot({ path: info.outputPath("wallet-pending-phone.png") });

  // Staff decline it; the customer reads why and sends the right TrxID.
  const row = (ref: string) => page.getByRole("row").filter({ hasText: ref });
  await page.goto("/admin/payments");
  await row(`${trx}A`).getByRole("cell", { name: `${trx}A` }).click();
  const review = page.getByRole("dialog", { name: "Top-up request" });
  await review.getByRole("button", { name: "Decline" }).click();
  await expect(review.getByLabel("Reason")).toHaveValue("Payment not received");
  await review.getByRole("button", { name: "Decline" }).click();
  await expect(row(`${trx}A`)).toHaveCount(0);
  await phone.reload();
  await expect(phone.getByText("৳500 top-up declined")).toBeVisible();
  await expect(phone.getByText("bKash · Payment not received")).toBeVisible();
  await phone.getByRole("button", { name: "Add money" }).click();
  await form.getByLabel("TrxID").fill(`${trx} b`);
  await form.getByRole("button", { name: "Submit" }).click();
  await expect(phone.getByText("৳500 top-up pending")).toBeVisible();

  // The overview says that one waits; staff approve it.
  await page.goto("/admin");
  await page.getByRole("link", { name: /top-up requests?$/ }).click();
  await page.waitForURL(/\/admin\/payments/);
  await row(`${trx}B`).getByRole("cell", { name: `${trx}B` }).click();
  await expect(review.getByText("৳0 → ৳500")).toBeVisible();
  await page.screenshot({ path: info.outputPath("wallet-review.png") });
  await review.getByRole("button", { name: "Approve" }).click();
  await expect(row(`${trx}B`)).toHaveCount(0);

  // Nobody else can use that TrxID, however they write it.
  const ctx2 = await browser.newContext({ ...devices["iPhone 13"], baseURL: info.project.use.baseURL, locale: "en-GB" });
  const second = await ctx2.newPage(); // not watched: the browser logs the 409 as an error
  await signInCustomer(second, other, password);
  await second.goto("/app/billing");
  await second.getByRole("button", { name: "Add money" }).click();
  const again = second.getByRole("dialog", { name: "Add money" });
  await again.getByRole("button", { name: "৳500" }).click();
  await again.getByLabel("TrxID").fill(`${trx} b`.toLowerCase());
  await again.getByRole("button", { name: "Submit" }).click();
  await expect(again.getByText("This TrxID was already used.")).toBeVisible();
  await expect(second.getByTestId("balance")).toHaveText("৳0");
  await ctx2.close();

  // The customer buys, and is short of money for a second term.
  await phone.reload();
  await expect(phone.getByTestId("balance")).toHaveText("৳500");
  await phone.goto("/app/plans");
  await card.getByRole("button", { name: "Buy" }).click();
  await phone.getByRole("dialog", { name: `Buy ${planName}?` }).getByRole("button", { name: "Buy" }).click();
  await expect(phone.getByText("Your plan is active.")).toBeVisible();
  await expect(card).toContainText("Your plan");
  await card.getByRole("button", { name: "Renew" }).click();
  const short = phone.getByRole("dialog", { name: "Not enough balance" });
  await expect(short).toContainText("Still needed৳100");
  await short.getByRole("button", { name: "Cancel" }).click();
  await phone.goto("/app/billing");
  await expect(phone.getByTestId("balance")).toHaveText("৳200");
  await expect(phone.getByRole("listitem").filter({ hasText: "Plan bought" })).toContainText("−৳300");

  // They turn automatic renewal on; it says what is missing, and stays on.
  const renews = phone.getByRole("switch", { name: "Auto-renew" });
  await expect(renews).not.toBeChecked();
  await renews.click();
  await expect(renews).toBeChecked();
  await expect(phone.getByText(/^৳100 more is needed to renew on /)).toBeVisible();
  await phone.reload();
  await expect(renews).toBeChecked();
  await expect(phone.getByRole("button", { name: "Add ৳100" })).toBeVisible();
  await phone.screenshot({ path: info.outputPath("wallet-auto-renew-phone.png") });

  // A dearer plan starts today for the 30 days left: ৳1 a day more.
  const article = (name: string) => phone.getByRole("article").filter({ hasText: `${name} ${stamp}` });
  await phone.goto("/app/plans");
  await article("Big").getByRole("button", { name: "Switch" }).click();
  const change = phone.getByRole("dialog", { name: `Switch to Big ${stamp}?` });
  await expect(change).toContainText("Extra for the 30 days left৳30");
  await phone.screenshot({ path: info.outputPath("wallet-change-now-phone.png") });
  await change.getByRole("button", { name: "Switch" }).click();
  await expect(article("Big")).toContainText("Your plan");
  await expect(phone.getByText(/^৳160 more is needed to renew on /)).toBeVisible();

  // A cheaper one waits for the end of the term, and can be cancelled.
  await article("Small").getByRole("button", { name: "Switch" }).click();
  const next = phone.getByRole("dialog", { name: `Switch to Small ${stamp}?` });
  await expect(next).toContainText("To pay today৳0");
  await next.getByRole("button", { name: "Switch" }).click();
  await expect(phone.getByText(new RegExp(`^Small ${stamp} starts on .* for ৳150\\.$`))).toBeVisible();
  await phone.screenshot({ path: info.outputPath("wallet-change-next-phone.png") });
  await article("Small").getByRole("button", { name: "Cancel" }).click();
  await expect(article("Small").getByRole("button", { name: "Switch" })).toBeVisible();
  await expect(phone.getByText(/^৳160 more is needed to renew on /)).toBeVisible();
  await phone.goto("/app/billing");
  await expect(phone.getByTestId("balance")).toHaveText("৳170");
  await phone.getByRole("link", { name: "Invoices and plan history" }).click();
  await expect(phone.getByRole("heading", { name: "Invoices and plan history" })).toBeVisible();
  await expect(phone.getByText(planName).filter({ visible: true }).first()).toBeVisible();
  await ctx.close();

  // Staff see the ledger and the renewal on the user's page, and an old link still opens the payments.
  await page.goto("/admin/payments?status=succeeded");
  await expect(page.getByRole("tab", { name: "Payments" })).toHaveAttribute("aria-selected", "true");
  await page.goto(`/admin/users/${(await made.json()).data.id}`);
  const bought = page.getByRole("listitem").filter({ hasText: "Plan bought" });
  await expect(bought).toHaveCount(2);
  await expect(bought.filter({ hasText: planName })).toContainText("Customer");
  await expect(page.getByText("Auto-renew", { exact: true }).locator("..")).toContainText("৳160 short");

  // The plans leave the catalogue again.
  for (const id of [(await plan.json()).data.id, ...others]) await request.patch(`/api/v1/admin/plans/${id}`, { headers: auth, data: { public: false } });
  expect(problems).toEqual([]);
});
