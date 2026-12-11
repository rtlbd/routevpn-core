import { createHmac } from "node:crypto";
import { readFileSync } from "node:fs";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

/*
 * The card manager (ADR-0032) as staff use it: a superadmin with no
 * two-factor authentication yet (ROUTEVPN_E2E_ADMIN_EMAIL / _PASSWORD, made
 * with `admin create-superadmin`) turns it on through the API, signs in to
 * the dashboard, generates a batch, downloads the CSV and the PDF, downloads
 * the unused cards again from the batch, finds a card by the serial printed
 * on it, and suspends and removes the batch. The account is left with 2FA on: use a
 * new one for each run, and not the account the Go e2e tests sign in with.
 *
 * The test brings its own plan (a fresh database has none), so it depends on
 * nothing but the account.
 */
const EMAIL = process.env.ROUTEVPN_E2E_ADMIN_EMAIL ?? "";
const PASSWORD = process.env.ROUTEVPN_E2E_ADMIN_PASSWORD ?? "";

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

/** Turns on 2FA; returns the secret and the enrolling session's auth header. */
async function enableMfa(api: APIRequestContext): Promise<{ secret: Buffer; auth: Record<string, string> }> {
  const login = await api.post("/api/v1/auth/login", { data: { email: EMAIL, password: PASSWORD } });
  expect(login.status(), await login.text()).toBe(200);
  const body = await login.json();
  test.skip(body.data.mfa_required, "the superadmin already has 2FA: use a new account");
  const auth = { Authorization: `Bearer ${body.data.tokens.access_token}` };
  const setup = await (await api.post("/api/v1/profile/2fa/setup", { headers: auth })).json();
  const secret = base32(setup.data.secret);
  const on = await api.post("/api/v1/profile/2fa/enable", { headers: auth, data: { password: PASSWORD, code: totp(secret, Date.now()) } });
  expect(on.status(), await on.text()).toBe(200);
  // The session that enrolled the second factor may use the admin API.
  return { secret, auth };
}

/** A plan of its own to issue cards for. */
async function createPlan(api: APIRequestContext, auth: Record<string, string>): Promise<string> {
  const stamp = Date.now().toString(36);
  const res = await api.post("/api/v1/admin/plans", {
    headers: auth,
    data: { code: `e2e-cards-${stamp}`, name: `E2E cards ${stamp}`, public: false, duration_days: 30, device_limit: 2 },
  });
  expect(res.status(), await res.text()).toBe(201);
  return (await res.json()).data.id as string;
}

async function signIn(page: Page, secret: Buffer) {
  await page.goto("/login");
  await page.getByLabel("Email").fill(EMAIL);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in" }).click();
  // The enrolment used this step's code; the next step's is still accepted.
  await page.getByLabel("Code").fill(totp(secret, Date.now() + 30000));
  await page.getByRole("button", { name: "Verify" }).click();
  await page.waitForURL((u) => !u.pathname.startsWith("/login"));
}

test("staff generate, export, export again, suspend and remove a batch of scratch cards", async ({ page, request }, info) => {
  test.skip(!EMAIL || !PASSWORD, "ROUTEVPN_E2E_ADMIN_EMAIL / ROUTEVPN_E2E_ADMIN_PASSWORD are not set");
  test.skip(info.project.name !== "desktop", "one run is enough: it turns on 2FA for the account");
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(String(e)));

  const { secret, auth } = await enableMfa(request);
  const planId = await createPlan(request, auth);
  await signIn(page, secret);

  // The sidebar has the card manager.
  await page.goto("/admin");
  await page.getByRole("link", { name: "Card Manager" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Card Manager" })).toBeVisible();
  for (const label of ["Total batches", "Total cards", "Not active", "Active", "Expired"]) {
    await expect(page.getByText(label, { exact: true }).first()).toBeVisible();
  }

  // Generate 12 cards as CSV.
  const name = `E2E batch ${Date.now()}`;
  await page.getByRole("textbox", { name: "Batch name", exact: true }).fill(name);
  await page.getByRole("spinbutton", { name: "Quantity" }).fill("12");
  await page.getByRole("combobox", { name: "Plan", exact: true }).selectOption(planId);
  await page.getByLabel("Export format").selectOption("csv");
  const csvDownload = page.waitForEvent("download");
  await page.getByRole("button", { name: "Create", exact: true }).click();
  const csv = readFileSync((await (await csvDownload).path())!, "utf8").replace(/^﻿/, "").trim().split("\r\n");
  expect(csv[0]).toBe("Card Number,Batch Name,Plan,Plan Duration (Days),Status,Serial");
  expect(csv).toHaveLength(13);
  for (const row of csv.slice(1)) expect(row).toMatch(/^\d{12},.*,#\d{5}$/);
  await expect(page.getByText("12 cards created.")).toBeVisible();

  // The same numbers as a printable PDF, from the result window.
  const pdfDownload = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download PDF" }).click();
  const pdf = readFileSync((await (await pdfDownload).path())!);
  expect(pdf.subarray(0, 5).toString()).toBe("%PDF-");
  await page.screenshot({ path: test.info().outputPath("result.png") });
  await page.getByRole("button", { name: "I have saved the file" }).click();

  // The batch is listed with 12 cards not active.
  const row = page.getByRole("row").filter({ hasText: name });
  await expect(row).toContainText("12");
  await page.screenshot({ path: test.info().outputPath("card-manager.png"), fullPage: true });

  // A lost file: the batch gives its unused cards again, the same numbers.
  await row.getByText(name).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("Download the 12 cards that are not active yet", { exact: false })).toBeVisible();
  const againDownload = page.waitForEvent("download");
  await dialog.getByRole("button", { name: "Unused cards (CSV)" }).click();
  const again = readFileSync((await (await againDownload).path())!, "utf8").replace(/^﻿/, "").trim().split("\r\n");
  expect(again).toEqual(csv);
  // The serial printed on a card finds it.
  await dialog.getByRole("searchbox").fill("#7");
  await expect(dialog.getByRole("row").filter({ hasText: /#\d{5}/ })).toHaveCount(1);
  await expect(dialog.getByRole("row").filter({ hasText: "#00007" })).toHaveCount(1);
  await expect(dialog.getByRole("row").filter({ hasText: csv[7]!.slice(8, 12) })).toContainText("Not active");
  await page.screenshot({ path: test.info().outputPath("batch-detail.png") });
  await dialog.getByRole("button", { name: "Close" }).last().click();

  // Suspend, then remove, each confirmed with a reason.
  await row.getByRole("button", { name: "Suspend" }).click();
  await page.getByLabel("Reason").fill("e2e check");
  await page.getByRole("dialog").getByRole("button", { name: "Suspend" }).click();
  await expect(row.getByText("Suspended")).toBeVisible();
  await row.getByRole("button", { name: "Remove" }).click();
  await page.getByLabel("Reason").fill("e2e cleanup");
  await page.getByRole("dialog").getByRole("button", { name: "Remove batch" }).click();
  await expect(page.getByRole("row").filter({ hasText: name })).toHaveCount(0);
  await page.getByLabel("Status", { exact: true }).selectOption("removed");
  await expect(page.getByRole("row").filter({ hasText: name })).toContainText("Removed");

  // VPN sessions are reachable from the sidebar; the stack has no node
  // traffic, so the list is either empty or real rows, never an error.
  await page.goto("/admin");
  await page.getByRole("link", { name: "Sessions" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Sessions" })).toBeVisible();
  await expect(page.getByRole("table").or(page.getByText("No sessions match."))).toBeVisible();
  await page.getByLabel("User ID").fill("not-a-uuid");
  await expect(page.getByLabel("User ID")).toHaveAttribute("aria-invalid", "true");

  expect(problems).toEqual([]);
});
