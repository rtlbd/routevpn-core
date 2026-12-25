import { createHmac } from "node:crypto";
import { readFileSync } from "node:fs";
import { expect, type APIRequestContext, type Page } from "@playwright/test";
import { test } from "./support/test";

/*
 * The card manager (ADR-0032, ADR-0041) as staff use it. Two superadmins
 * made with `admin create-superadmin`, neither with two-factor
 * authentication yet:
 *
 *   ROUTEVPN_E2E_ADMIN_EMAIL / _PASSWORD        creates the batch in the browser
 *   ROUTEVPN_E2E_APPROVER_EMAIL / _PASSWORD     approves through the API
 *
 * Both turn 2FA on through the API. The creator signs in to the dashboard,
 * generates a batch, downloads the CSV and the PDF, and sees that the batch
 * works at once (a superadmin's batch is approved when made, ADR-0041), and
 * makes a single card without a name.
 * The approver then makes the creator an admin: an admin's batch waits for
 * a second administrator (migration 00032), which the approver is. Then
 * the creator downloads the unused cards again, finds a card by the serial
 * printed on it, shows its number in one click, suspends it, and suspends
 * and removes the batch. A customer signs in to the dashboard with one of
 * the cards, by its number alone (amendment of 2026-12-18 to ADR-0031),
 * and the card then shows its owner. Both accounts are left with 2FA on, and the creator as an
 * admin: use new ones for each run, and not the account the Go e2e tests
 * sign in with.
 *
 * The test brings its own plan (a fresh database has none), so it depends on
 * nothing but the two accounts.
 */
const EMAIL = process.env.ROUTEVPN_E2E_ADMIN_EMAIL ?? "";
const PASSWORD = process.env.ROUTEVPN_E2E_ADMIN_PASSWORD ?? "";
const APPROVER_EMAIL = process.env.ROUTEVPN_E2E_APPROVER_EMAIL ?? "";
const APPROVER_PASSWORD = process.env.ROUTEVPN_E2E_APPROVER_PASSWORD ?? "";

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
async function enableMfa(api: APIRequestContext, email: string, password: string): Promise<{ secret: Buffer; auth: Record<string, string> }> {
  const login = await api.post("/api/v1/auth/login", { data: { email, password } });
  expect(login.status(), await login.text()).toBe(200);
  const body = await login.json();
  test.skip(body.data.mfa_required, `${email} already has 2FA: use a new account`);
  const auth = { Authorization: `Bearer ${body.data.tokens.access_token}` };
  const setup = await (await api.post("/api/v1/profile/2fa/setup", { headers: auth })).json();
  const secret = base32(setup.data.secret);
  const on = await api.post("/api/v1/profile/2fa/enable", { headers: auth, data: { password, code: totp(secret, Date.now()) } });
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
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  // The enrolment used this step's code; the next step's is still accepted.
  await page.getByLabel("Code").fill(totp(secret, Date.now() + 30000));
  await page.getByRole("button", { name: "Verify" }).click();
  await page.waitForURL((u) => !u.pathname.startsWith("/login"));
}

test("staff generate, approve, export, export again, reveal, suspend and remove scratch cards", async ({ browser, page, request }, info) => {
  test.skip(!EMAIL || !PASSWORD, "ROUTEVPN_E2E_ADMIN_EMAIL / ROUTEVPN_E2E_ADMIN_PASSWORD are not set");
  test.skip(!APPROVER_EMAIL || !APPROVER_PASSWORD, "ROUTEVPN_E2E_APPROVER_EMAIL / ROUTEVPN_E2E_APPROVER_PASSWORD are not set");
  test.skip(info.project.name !== "desktop", "one run is enough: it turns on 2FA for the accounts");
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(String(e)));

  const { secret, auth } = await enableMfa(request, EMAIL, PASSWORD);
  const approver = await enableMfa(request, APPROVER_EMAIL, APPROVER_PASSWORD);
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
  await page.getByRole("button", { name: "Make cards" }).click();
  await page.getByRole("spinbutton", { name: "Quantity" }).fill("12");
  await page.getByRole("combobox", { name: "Plan", exact: true }).selectOption(planId);
  await page.getByRole("textbox", { name: "Batch name (optional)", exact: true }).fill(name);
  await page.getByLabel("Export format").selectOption("csv");
  const csvDownload = page.waitForEvent("download");
  await page.getByRole("button", { name: "Make 12 cards" }).click();
  const csv = readFileSync((await (await csvDownload).path())!, "utf8").replace(/^﻿/, "").trim().split("\r\n");
  expect(csv[0]).toBe("Card Number,Batch Name,Plan,Plan Duration (Days),Status,Serial");
  expect(csv).toHaveLength(13);
  // The number is a text formula (="…") so spreadsheets keep all 12 digits.
  for (const row of csv.slice(1)) expect(row).toMatch(/^"=""\d{12}""",.*,#\d{5}$/);
  const numbers = csv.slice(1).map((r) => r.match(/\d{12}/)![0]);
  await expect(page.getByText("12 cards created.")).toBeVisible();
  // A superadmin's staff batch is approved when it is made.
  await expect(page.getByText("As a superadmin, your batch is approved at once", { exact: false })).toBeVisible();
  await expect(page.getByText("another administrator has to approve the batch", { exact: false })).toHaveCount(0);

  // The same numbers as a printable PDF, from the result window.
  const pdfDownload = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download PDF" }).click();
  const pdf = readFileSync((await (await pdfDownload).path())!);
  expect(pdf.subarray(0, 5).toString()).toBe("%PDF-");
  await page.screenshot({ path: test.info().outputPath("result.png") });
  await page.getByRole("button", { name: "I have saved the file" }).click();

  // The batch is listed as active, with nothing to approve.
  const row = page.getByRole("row").filter({ hasText: name });
  await expect(row).toContainText("12");
  await expect(row).toContainText("Active");
  await expect(row).not.toContainText("Awaiting approval");
  await expect(row.getByRole("button", { name: "Approve" })).toHaveCount(0);
  await page.screenshot({ path: test.info().outputPath("card-manager.png"), fullPage: true });

  // One card needs no name: its number is shown large, to copy, and no file
  // is saved unasked.
  let saved = 0;
  page.on("download", () => saved++);
  await page.getByRole("button", { name: "Make cards" }).click();
  await page.getByRole("spinbutton", { name: "Quantity" }).fill("1");
  await page.getByRole("combobox", { name: "Plan", exact: true }).selectOption(planId);
  await expect(page.getByLabel("Export format")).toHaveCount(0);
  await page.getByRole("button", { name: "Make 1 card" }).click();
  const one = page.getByRole("dialog", { name: "1 card ready" });
  await expect(one.getByText(/^\d{4} \d{4} \d{4}$/)).toBeVisible();
  await expect(one.getByRole("button", { name: "Copy number" })).toBeVisible();
  await page.screenshot({ path: test.info().outputPath("single-card.png") });
  await one.getByRole("button", { name: "Close" }).last().click();
  await expect(page.getByRole("row").filter({ hasText: /Single \d{1,2} \w+ \d{4} \d{2}:\d{2}/ }).first()).toBeVisible();
  expect(saved).toBe(0);

  // An admin's batch still needs a second administrator: the approver makes
  // the creator an admin, the creator's next batch waits, the creator cannot
  // approve it, and the approver can.
  const me = await request.get("/api/v1/profile", { headers: auth });
  expect(me.status(), await me.text()).toBe(200);
  const creatorId = (await me.json()).data.id as string;
  const demote = await request.put(`/api/v1/admin/users/${creatorId}/roles`, { headers: approver.auth, data: { roles: ["admin"] } });
  expect(demote.status(), await demote.text()).toBe(200);
  const second = await request.post("/api/v1/admin/card-batches", { headers: auth, data: { name: `E2E pending ${Date.now()}`, plan_id: planId, count: 1 } });
  expect(second.status(), await second.text()).toBe(201);
  const pending = (await second.json()).data.batch as { id: string; status: string; self_approved: boolean };
  expect(pending.status).toBe("pending");
  expect(pending.self_approved).toBe(false);
  const own = await request.post(`/api/v1/admin/card-batches/${pending.id}/approve`, { headers: auth, data: { reason: "e2e own batch" } });
  expect(own.status(), await own.text()).toBe(403);
  const approve = await request.post(`/api/v1/admin/card-batches/${pending.id}/approve`, { headers: approver.auth, data: { reason: "e2e second administrator" } });
  expect(approve.status(), await approve.text()).toBe(200);
  const tidy = await request.post(`/api/v1/admin/card-batches/${pending.id}/remove`, { headers: auth, data: { reason: "e2e cleanup" } });
  expect(tidy.status(), await tidy.text()).toBe(200);

  // A lost file: the batch gives its unused cards again, the same numbers.
  await row.getByText(name).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("Download the 12 unused cards again")).toBeVisible();
  const againDownload = page.waitForEvent("download");
  await dialog.getByRole("button", { name: "CSV" }).click();
  const again = readFileSync((await (await againDownload).path())!, "utf8").replace(/^﻿/, "").trim().split("\r\n");
  expect(again).toEqual(csv);
  // The serial printed on a card finds it.
  await dialog.getByRole("searchbox").fill("#7");
  await expect(dialog.getByRole("row").filter({ hasText: /#\d{5}/ })).toHaveCount(1);
  await expect(dialog.getByRole("row").filter({ hasText: "#00007" })).toHaveCount(1);
  const card7 = dialog.getByRole("row").filter({ hasText: "#00007" });
  await expect(card7).toContainText(numbers[6]!.slice(-4));
  await expect(card7).toContainText("Not active");
  await page.screenshot({ path: test.info().outputPath("batch-detail.png") });

  // An admin shows the full number of one card in one click: no reason,
  // no second step (ADR-0041, amended).
  // The row opens the card, which holds what can be done with it.
  await card7.click();
  const detail = page.getByRole("dialog", { name: "Card #00007" });
  await detail.getByRole("button", { name: "Show number" }).click();
  const reveal = page.getByRole("dialog", { name: "Show the number of card #00007" });
  await expect(reveal.getByLabel("Reason")).toHaveCount(0);
  await expect(reveal).toContainText(numbers[6]!.replace(/(\d{4})(?=\d)/g, "$1 "));
  await reveal.getByRole("button", { name: "Close" }).first().click();
  await expect(reveal).toHaveCount(0);

  // One card is suspended, with a reason, and no longer works.
  await detail.getByRole("button", { name: "Suspend" }).click();
  const confirm = page.getByRole("dialog", { name: "Suspend card #00007?" });
  await confirm.getByLabel("Reason").fill("e2e card reported stolen");
  await confirm.getByRole("button", { name: "Suspend card" }).click();
  await expect(confirm).toHaveCount(0);
  await expect(detail.getByRole("button", { name: "Reactivate" })).toBeVisible();
  await detail.getByRole("button", { name: "Close" }).last().click();
  await expect(detail).toHaveCount(0);
  await expect(card7).toContainText("Suspended");
  await expect(card7).toContainText("e2e card reported stolen");
  const stolen = await request.post("/api/v1/cards/activate", { data: { code: numbers[6], device: { name: "e2e phone", platform: "android" } } });
  expect(stolen.status(), await stolen.text()).toBe(422);
  await dialog.getByRole("button", { name: "Close" }).last().click();

  // A customer signs in with a card's number alone and lands on the
  // ordinary dashboard, with the plan's device limit (2).
  const { baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch } = info.project.use;
  const customer = await browser.newContext({ baseURL, viewport, userAgent, deviceScaleFactor, isMobile, hasTouch });
  const shop = await customer.newPage();
  shop.on("pageerror", (e) => problems.push(String(e)));
  await shop.goto("/card");
  await expect(shop.getByRole("tab", { name: "Card number" })).toHaveAttribute("aria-selected", "true");
  await shop.getByLabel("Card number").fill(numbers[0]!);
  await expect(shop.getByLabel("Card number")).toHaveValue(numbers[0]!.replace(/(\d{4})(?=\d)/g, "$1 "));
  await shop.getByRole("button", { name: "Sign in", exact: true }).click();
  await shop.waitForURL((u) => u.pathname.startsWith("/app"));
  await expect(shop.getByText("0 / 2")).toBeVisible();
  await shop.goto("/app/account");
  await expect(shop.getByText(`•••• ${numbers[0]!.slice(-4)}`).first()).toBeVisible();
  await expect(shop.getByText("Change password")).toHaveCount(0);
  await shop.screenshot({ path: info.outputPath("card-account.png"), fullPage: true });
  // Signed out and in again with the same number: the same account.
  await shop.getByRole("button", { name: "Account menu" }).filter({ visible: true }).first().click();
  await shop.getByRole("menuitem", { name: "Sign out" }).click();
  await shop.waitForURL((u) => u.pathname === "/" || u.pathname.startsWith("/login"));
  await shop.goto("/login?with=card");
  await shop.getByLabel("Card number").fill(numbers[0]!);
  await shop.getByRole("button", { name: "Sign in", exact: true }).click();
  await shop.waitForURL((u) => u.pathname.startsWith("/app"));
  await expect(shop.getByText("0 / 2")).toBeVisible();
  await customer.close();

  // The activated card's window shows its owner: a card account
  // (no address), linked to the account for staff with users:read.
  await row.getByText(name).click();
  const owned = page.getByRole("dialog");
  await owned.getByRole("searchbox").fill("#1");
  const card1 = owned.getByRole("row").filter({ hasText: "#00001" });
  await expect(card1).toContainText("Active");
  await card1.click();
  const ownedCard = page.getByRole("dialog", { name: "Card #00001" });
  const ownerLink = ownedCard.getByRole("link", { name: "Card account" });
  await expect(ownerLink).toBeVisible();
  await expect(ownerLink).toHaveAttribute("href", /^\/admin\/users\/[0-9a-f-]{36}$/);
  await ownedCard.getByRole("button", { name: "Close" }).last().click();
  await expect(ownedCard).toHaveCount(0);

  // Suspend, then remove, in the batch's window, each with a reason.
  const batchWindow = page.getByRole("dialog", { name, exact: true });
  await batchWindow.getByRole("button", { name: "Suspend" }).click();
  const suspendBatch = page.getByRole("dialog", { name: /^Suspend / });
  await suspendBatch.getByLabel("Reason").fill("e2e check");
  await suspendBatch.getByRole("button", { name: "Suspend" }).click();
  await expect(suspendBatch).toHaveCount(0);
  await batchWindow.getByRole("button", { name: "Remove" }).click();
  const removeBatch = page.getByRole("dialog", { name: /^Remove / });
  await removeBatch.getByLabel("Reason").fill("e2e cleanup");
  await removeBatch.getByRole("button", { name: "Remove batch" }).click();
  // The confirmation stays open until the removal succeeds, and while a
  // dialog is open the table is aria-hidden: a row check would pass at once.
  await expect(removeBatch).toHaveCount(0);
  await batchWindow.getByRole("button", { name: "Close" }).last().click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("row").filter({ hasText: name })).toHaveCount(0);
  await page.getByLabel("Status", { exact: true }).selectOption("removed");
  await expect(page.getByRole("row").filter({ hasText: name })).toContainText("Removed");

  // VPN sessions are reachable from the sidebar; the stack has no node
  // traffic, so the list is either empty or real rows, never an error.
  await page.goto("/admin");
  await page.getByRole("link", { name: "Sessions" }).first().click();
  await expect(page.getByRole("heading", { level: 1, name: "Sessions" })).toBeVisible();
  await expect(page.getByRole("table").or(page.getByText("No sessions match."))).toBeVisible();
  const searched = page.waitForResponse((r) => r.url().includes("/api/v1/admin/vpn-sessions?") && new URL(r.url()).searchParams.get("email") === "nobody-has-this@");
  await page.getByLabel("Find an email").fill("nobody-has-this@");
  expect((await searched).status()).toBe(200);
  await expect(page.getByText("No sessions match.")).toBeVisible();
  await expect(page).toHaveURL(/\/admin\/sessions\?q=nobody-has-this/);

  expect(problems).toEqual([]);
});
