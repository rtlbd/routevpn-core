import { expect, test, type CDPSession, type Page } from "@playwright/test";

/*
 * Passkeys (ADR-0043) with Chromium's virtual authenticator (CDP WebAuthn
 * domain): a customer adds a passkey, signs in with it, removes it, and the
 * removed passkey no longer signs in.
 *
 * WebAuthn needs a secure context whose host equals the Relying Party ID.
 * The API's development RP ID is "localhost" (WEBAUTHN_RP_ID), so this runs
 * only when ROUTEVPN_WEB_URL's host is localhost (e.g. http://localhost:8080),
 * or ROUTEVPN_PASSKEY_URL names such an address (CI forwards localhost:8080
 * to Nginx); elsewhere (127.0.0.1, http://nginx:8080) every ceremony would
 * fail with a SecurityError, and the spec skips.
 */

const MAIL = process.env.ROUTEVPN_MAIL_URL ?? "http://127.0.0.1:8025";
const PASSWORD = "e2e dashboard passphrase";

// CI opens the dashboard through a forwarder on localhost (e2e/support/forward.mjs).
if (process.env.ROUTEVPN_PASSKEY_URL) test.use({ baseURL: process.env.ROUTEVPN_PASSKEY_URL });
test.skip(({ baseURL }) => !baseURL || new URL(baseURL).hostname !== "localhost", "passkeys need the dashboard at http(s)://localhost (the API's development WebAuthn RP ID); set ROUTEVPN_WEB_URL=http://localhost:8080");
test.skip(({ browserName }) => browserName !== "chromium", "the virtual authenticator is a Chromium DevTools Protocol feature");

/** Fails the test on console errors, page errors and CSP violations (as customer.spec.ts). */
function watch(page: Page) {
  const problems: string[] = [];
  page.on("console", (m) => {
    // A refresh attempt without a session answers 401/422, and a removed
    // passkey is refused with 401: expected, not a fault.
    if (m.type() === "error" && !/status of (401|422)/.test(m.text())) problems.push(m.text());
  });
  page.on("pageerror", (e) => problems.push(String(e)));
  return problems;
}

/** The confirmation link from Mailpit (as customer.spec.ts). */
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

/** A platform authenticator that keeps discoverable credentials and verifies the user without asking. */
async function virtualAuthenticator(page: Page): Promise<{ cdp: CDPSession; authenticatorId: string }> {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("WebAuthn.enable", { enableUI: false });
  const { authenticatorId } = await cdp.send("WebAuthn.addVirtualAuthenticator", {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });
  return { cdp, authenticatorId };
}

async function signOut(page: Page) {
  await page.getByRole("button", { name: "Account menu" }).filter({ visible: true }).first().click();
  await page.getByRole("menuitem", { name: "Sign out" }).click();
  await page.waitForURL((u) => u.pathname === "/" || u.pathname.startsWith("/login"));
}

test("a customer adds a passkey, signs in with it and removes it", async ({ page }, info) => {
  const problems = watch(page);
  const { cdp, authenticatorId } = await virtualAuthenticator(page);
  const email = `web-e2e-passkey-${info.project.name}-${Date.now()}@example.com`;

  // Register and confirm the address (a passkey needs a confirmed one).
  await page.goto("/register");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page.getByRole("heading", { name: "Check your inbox" })).toBeVisible();
  await page.goto(await mailLink(email, "/verify-email"));
  await expect(page.getByRole("heading", { name: "Email confirmed" })).toBeVisible();

  await page.goto("/login");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL("**/app");

  // Add one: name and password, then the (virtual) authenticator.
  await page.goto("/app/account");
  await expect(page.getByText("No passkey yet")).toBeVisible();
  await page.getByRole("button", { name: "Add a passkey" }).click();
  const add = page.getByRole("dialog", { name: "Add a passkey" });
  await expect(add.getByLabel("Name", { exact: true })).not.toHaveValue("");
  await add.getByLabel("Name", { exact: true }).fill("E2E key");
  await add.getByLabel("Password").fill(PASSWORD);
  await add.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByText("Passkey added.")).toBeVisible();
  await expect(add).toBeHidden();
  await expect(page.getByText("E2E key", { exact: true })).toBeVisible();
  await expect(page.getByText("not used yet")).toBeVisible();

  const { credentials } = await cdp.send("WebAuthn.getCredentials", { authenticatorId });
  expect(credentials).toHaveLength(1);
  expect(credentials[0]?.isResidentCredential).toBe(true);
  expect(credentials[0]?.rpId).toBe("localhost");

  // Sign out, then in with the passkey alone; the session counts as two-factor.
  await signOut(page);
  await page.goto("/login");
  const profile = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/v1/profile" && r.request().method() === "GET" && r.ok());
  await page.getByRole("button", { name: "Sign in with a passkey" }).click();
  await page.waitForURL("**/app");
  expect(((await (await profile).json()) as { data: { passkey_session: boolean } }).data.passkey_session).toBe(true);

  // The refresh token is still an HttpOnly cookie, and nothing went to storage.
  const refresh = (await page.context().cookies()).find((c) => c.name.endsWith("routevpn_refresh"));
  expect(refresh?.httpOnly).toBe(true);
  const stored = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
  expect(stored).not.toMatch(/token|credential|clientDataJSON|E2E key/i);

  await page.goto("/app/account");
  await expect(page.getByText(/used .*(ago|now)/)).toBeVisible();

  // Remove it, confirmed with the password.
  await page.getByRole("button", { name: "Remove: E2E key" }).click();
  const remove = page.getByRole("dialog", { name: "Remove E2E key?" });
  await remove.getByLabel("Password").fill(PASSWORD);
  await remove.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(page.getByText("Passkey removed.")).toBeVisible();
  await expect(page.getByText("No passkey yet")).toBeVisible();

  // The authenticator still holds it, but the account no longer accepts it.
  await signOut(page);
  await page.goto("/login");
  await page.getByRole("button", { name: "Sign in with a passkey" }).click();
  await expect(page.getByRole("alert")).toContainText("This passkey was not accepted");
  await expect(page).toHaveURL(/\/login/);

  expect(problems).toEqual([]);
});
