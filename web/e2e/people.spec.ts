import { createHmac } from "node:crypto";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

/*
 * Quick user creation (ADR-0045) as staff use it: a superadmin made with
 * `admin create-superadmin`, without two-factor authentication yet,
 *
 *   ROUTEVPN_E2E_PEOPLE_EMAIL / _PASSWORD
 *
 * turns 2FA on through the API, signs in to the dashboard, creates a user
 * with a generated password and a free plan, copies nothing but reads the
 * sign-in details from the "User created" window, and the new user signs in
 * with them at once (no e-mail, no invitation). The account is left with 2FA
 * on: use a new one for each run, and not one another spec signs in with.
 */
const EMAIL = process.env.ROUTEVPN_E2E_PEOPLE_EMAIL ?? "";
const PASSWORD = process.env.ROUTEVPN_E2E_PEOPLE_PASSWORD ?? "";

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

test("staff create a user with a password and a free plan, and the user signs in with it", async ({ browser, page, request }, info) => {
  test.skip(!EMAIL || !PASSWORD, "ROUTEVPN_E2E_PEOPLE_EMAIL / ROUTEVPN_E2E_PEOPLE_PASSWORD are not set");
  test.skip(info.project.name !== "desktop", "one run is enough: it turns on 2FA for the account");
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(String(e)));
  page.on("console", (m) => m.type() === "error" && !/Cross-Origin-Opener-Policy header has been ignored/.test(m.text()) && problems.push(m.text()));

  const { secret, auth } = await enableMfa(request);
  const stamp = Date.now().toString(36);
  const planName = `E2E people ${stamp}`;
  const plan = await request.post("/api/v1/admin/plans", {
    headers: auth,
    data: { code: `e2e-people-${stamp}`, name: planName, public: false, duration_days: 30, device_limit: 2 },
  });
  expect(plan.status(), await plan.text()).toBe(201);
  const planId = (await plan.json()).data.id as string;
  await signIn(page, secret);

  await page.goto("/admin/users");
  await page.getByRole("button", { name: "Create user" }).click();
  const form = page.getByRole("dialog", { name: "New user" });
  const email = `web-e2e-people-${stamp}@example.com`;
  await form.getByLabel("Name (optional)").fill("Rafiq Hasan");
  await form.getByLabel("Email").fill(email);
  // The plan needs a password first.
  await expect(form.getByLabel("Plan (optional)")).toBeDisabled();
  await form.getByRole("button", { name: "Generate a password" }).click();
  const password = await form.getByLabel("Password", { exact: true }).inputValue();
  expect(password).toMatch(/^[A-HJ-NP-Za-km-np-z2-9]{16}$/);
  await form.getByLabel("Plan (optional)").selectOption(planId);
  // The plan has no price: only a grant is possible.
  await form.getByLabel("Reason (optional)").fill("e2e");
  await form.getByRole("button", { name: "Create and start plan" }).click();

  const done = page.getByRole("dialog", { name: "User created" });
  await expect(done.getByText(`${planName} is active until`, { exact: false })).toBeVisible();
  const details = await done.locator("pre").innerText();
  expect(details).toContain(`Email: ${email}`);
  expect(details).toContain(`Password: ${password}`);
  expect(details).toMatch(/Sign in: https?:\/\/[^\s]+\/login$/);
  await page.screenshot({ path: info.outputPath("created.png") });
  await done.getByRole("button", { name: "Close" }).last().click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByText(password)).toHaveCount(0);
  await page.getByLabel("Email starts with…").fill(email);
  await expect(page.getByRole("row").filter({ hasText: email })).toContainText("Rafiq Hasan");

  // The new user signs in at once with the handed-over details.
  const { baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use;
  const ctx = await browser.newContext({ baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch });
  const user = await ctx.newPage();
  user.on("pageerror", (e) => problems.push(String(e)));
  await user.goto("/login");
  await user.getByLabel("Email").fill(email);
  await user.getByLabel("Password").fill(password);
  await user.getByRole("button", { name: "Sign in", exact: true }).click();
  await user.waitForURL((u) => u.pathname.startsWith("/app"));
  await expect(user.getByText(planName).first()).toBeVisible();
  await ctx.close();

  expect(problems).toEqual([]);
});
