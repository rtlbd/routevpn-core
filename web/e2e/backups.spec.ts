import { createHmac } from "node:crypto";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

/*
 * The Backups page (ADR-0042) as a superadmin uses it, made with
 * `admin create-superadmin` and without two-factor authentication yet:
 *
 *   ROUTEVPN_E2E_BACKUPS_EMAIL / _PASSWORD
 *
 * The account turns 2FA on through the API (use a new one for each run),
 * signs in, opens the page from the sidebar, adds an off-host destination
 * (whose secret key is never shown again), saves the schedule and opens the
 * restore dialog. Nothing is carried out: without the backup runner on the
 * host (CI has none) the page says so and offers no backup; with one, the
 * same steps hold. tests/backups/runner_test.go runs the runner itself.
 *
 * The same account then opens the System page (ADR-0044; superadmins have
 * system:read): its heading and the Core version row, on desktop and phone,
 * where the section tabs switch between the build, processes and services.
 * A fresh stack may not have a server sample yet, so nothing below depends on
 * the host's figures.
 */
const EMAIL = process.env.ROUTEVPN_E2E_BACKUPS_EMAIL ?? "";
const PASSWORD = process.env.ROUTEVPN_E2E_BACKUPS_PASSWORD ?? "";

function base32(s: string): Buffer {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const c of s.replace(/=+$/, "").toUpperCase()) bits += alphabet.indexOf(c).toString(2).padStart(5, "0");
  const out: number[] = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) out.push(parseInt(bits.slice(i, i + 8), 2));
  return Buffer.from(out);
}

function totp(secret: Buffer, at: number): string {
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(at / 30000)));
  const h = createHmac("sha1", secret).update(step).digest();
  const o = h[h.length - 1]! & 0xf;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, "0");
}

async function enableMfa(api: APIRequestContext): Promise<Buffer> {
  const login = await api.post("/api/v1/auth/login", { data: { email: EMAIL, password: PASSWORD } });
  expect(login.status(), await login.text()).toBe(200);
  const body = await login.json();
  test.skip(body.data.mfa_required, `${EMAIL} already has 2FA: use a new account`);
  const auth = { Authorization: `Bearer ${body.data.tokens.access_token}` };
  const setup = await (await api.post("/api/v1/profile/2fa/setup", { headers: auth })).json();
  const secret = base32(setup.data.secret);
  const on = await api.post("/api/v1/profile/2fa/enable", { headers: auth, data: { password: PASSWORD, code: totp(secret, Date.now()) } });
  expect(on.status(), await on.text()).toBe(200);
  return secret;
}

async function signIn(page: Page, secret: Buffer) {
  await page.goto("/login");
  await page.getByLabel("Email").fill(EMAIL);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  // The enrolment used this step's code; the next step's is still accepted.
  await page.getByLabel("Code").fill(totp(secret, Date.now() + 30000));
  await page.getByRole("button", { name: "Verify" }).click();
  await page.waitForURL((u) => !u.pathname.startsWith("/login"));
}

test("staff add an off-host destination, save the schedule, open the restore dialog and the System page", async ({ page, request }, info) => {
  test.skip(!EMAIL || !PASSWORD, "ROUTEVPN_E2E_BACKUPS_EMAIL / ROUTEVPN_E2E_BACKUPS_PASSWORD are not set");
  test.skip(info.project.name !== "desktop", "one run is enough: it turns on 2FA for the account; the phone layout is looked at below");
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(String(e)));
  // Chrome's notice that an HTTP origin other than localhost (such as CI's
  // http://nginx:8080) cannot use COOP is about the test's address, not the app.
  page.on("console", (m) => m.type() === "error" && !/Cross-Origin-Opener-Policy header has been ignored/.test(m.text()) && problems.push(m.text()));

  const secret = await enableMfa(request);
  await signIn(page, secret);

  await page.goto("/admin");
  await page.getByRole("link", { name: "Backups" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Backups" })).toBeVisible();
  await expect(page.getByText("Backup runner", { exact: true }).first()).toBeVisible();
  await expect(page.getByText("Schedule and retention", { exact: true })).toBeVisible();

  // A destination: the secret key goes in once and never comes back.
  const name = `RouteS3 ${Date.now().toString(36)}`;
  const secretKey = `e2e${Date.now()}secretKEY`;
  await page.getByRole("button", { name: "Add destination" }).first().click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Name").fill(name);
  await dialog.getByLabel("Provider").selectOption("garage");
  await dialog.getByLabel("Endpoint").fill("https://s3.example.test");
  await dialog.getByLabel("Bucket", { exact: true }).fill("routevpn-e2e");
  await dialog.getByLabel("Region").fill("garage");
  await dialog.getByLabel("Access key ID").fill("GKe2eaccesskey");
  await dialog.getByLabel("Secret access key").fill(secretKey);
  // The form validates in the browser first: if no request leaves, fail with
  // what the dialog says (a field's message) instead of a missing toast.
  const created = page
    .waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith("/api/v1/admin/backups/destinations"), { timeout: 15_000 })
    .catch(async () => {
      throw new Error(`no destination was sent; the dialog says: ${await dialog.innerText().catch(() => "(closed)")}`);
    });
  await dialog.getByRole("button", { name: "Add destination" }).click();
  const res = await created;
  expect(res.status(), await res.text()).toBe(201);
  await expect(page.getByText("Destination added")).toBeVisible();
  await expect(page.getByText(name).first()).toBeVisible();
  await expect(page.locator("body")).not.toContainText(secretKey);

  // The schedule.
  const keep = page.getByLabel("Keep dumps for (days)");
  await keep.fill(String(Number(await keep.inputValue()) === 21 ? 20 : 21));
  await page.getByRole("button", { name: "Save schedule" }).click();
  await expect(page.getByText("Schedule saved; the runner applies it within a minute")).toBeVisible();

  await page.screenshot({ path: info.outputPath("backups-desktop.png"), fullPage: true });

  // The restore dialog opens only while the runner reports.
  const restore = page.getByRole("button", { name: "Restore database…" });
  if (await restore.isEnabled()) {
    await restore.click();
    await expect(page.getByRole("dialog").getByText("Step 1 of 3")).toBeVisible();
    await page.screenshot({ path: info.outputPath("restore-step1.png") });
    await page.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
  } else {
    await expect(page.getByText(/backup runner on the database host (has never reported|is not running)/).first()).toBeVisible();
    // The one command that sets it up (scripts/backup-setup.sh), ready to copy.
    await expect(page.getByText("sudo make backup-setup", { exact: true }).first()).toBeVisible();
  }

  // The phone layout of the same page.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Backups" })).toBeVisible();
  // Tables give way to cards on a phone.
  await expect(page.getByText(name).filter({ visible: true }).first()).toBeVisible();
  await page.screenshot({ path: info.outputPath("backups-phone.png"), fullPage: true });

  // The System page, from the sidebar on desktop.
  await page.setViewportSize({ width: 1280, height: 820 });
  await page.goto("/admin");
  await page.getByRole("navigation", { name: "Main menu" }).getByRole("link", { name: "System", exact: true }).click();
  await page.waitForURL((u) => u.pathname === "/admin/system");
  await expect(page.getByRole("heading", { level: 1, name: "System" })).toBeVisible();
  const coreRow = (p: Page) => p.locator("dt", { hasText: /^Core$/ }).filter({ visible: true }).first();
  await expect(coreRow(page)).toBeVisible();
  await expect(coreRow(page).locator("xpath=following-sibling::dd[1]")).not.toBeEmpty();
  await expect(page.getByText(/^(Everything is running|Needs attention)$/).first()).toBeVisible();
  await page.screenshot({ path: info.outputPath("system-desktop.png"), fullPage: true });

  // And on a phone.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "System" })).toBeVisible();
  await expect(coreRow(page)).toBeVisible();
  await page.screenshot({ path: info.outputPath("system-phone.png"), fullPage: true });
  // A phone shows one section at a time, chosen with the tabs.
  const tabs = page.getByRole("tablist", { name: "Sections" });
  await expect(tabs.getByRole("tab", { name: /^Summary/ })).toHaveAttribute("aria-selected", "true");
  await tabs.getByRole("tab", { name: /^Processes/ }).click();
  await expect(tabs.getByRole("tab", { name: /^Processes/ })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByText(/^(api|worker|nodegw)$/).filter({ visible: true }).first()).toBeVisible();
  await expect(page.locator("dt", { hasText: /^Core$/ }).filter({ visible: true })).toHaveCount(0);
  await tabs.getByRole("tab", { name: /^Services/ }).click();
  await expect(page.locator("dt", { hasText: /^PostgreSQL$/ }).filter({ visible: true })).toBeVisible();
  await page.screenshot({ path: info.outputPath("system-phone-services.png"), fullPage: true });

  expect(problems).toEqual([]);
});
