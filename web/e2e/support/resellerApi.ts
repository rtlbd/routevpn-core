import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { expect, type Page, type TestInfo } from "@playwright/test";
import { DOCS, SAMPLE_IDS, type DocId } from "../../src/lib/apidocs";

const run = promisify(execFile);

/*
 * The reseller API (ADR-0052) from the switch to the samples: staff turn it
 * on, the reseller makes a key on a phone and every Node sample of the guide
 * runs as the page shows it, against the real API. Only the example IDs and
 * e-mail address are replaced. Then staff turn the key off.
 *
 * `staff` is on the reseller's page; `phone` is signed in as the reseller,
 * without two-factor authentication.
 */
export async function resellerApi({ staff, phone, password, stamp, origin, info }: { staff: Page; phone: Page; password: string; stamp: string; origin: string; info: TestInfo }) {
  await phone.goto("/reseller/api");
  await expect(phone.getByText("The API is not turned on")).toBeVisible();

  await staff.getByRole("button", { name: "Turn API on" }).click();
  const settings = staff.getByRole("dialog", { name: /^API of / });
  await settings.getByLabel(/^Most it may spend in 24 hours/).fill("2000");
  await settings.getByLabel(/^Reason/).fill("Has a website");
  await settings.getByRole("button", { name: "Turn API on" }).click();
  await expect(settings).toHaveCount(0);
  await expect(staff.getByText(/Spent in 24 hours:/)).toContainText(/2,000\.00/);

  await phone.reload();
  await phone.getByRole("button", { name: "New key" }).click();
  const form = phone.getByRole("dialog", { name: "New key" });
  await form.getByLabel("Name").fill("Shop website");
  await form.getByLabel(/^Add customers and sell plans/).check();
  await form.getByLabel(/^Most it may spend in 24 hours/).fill("1000");
  await form.getByLabel("Your password").fill(password);
  await form.getByRole("button", { name: "Make key" }).click();
  const made = phone.getByRole("dialog", { name: "Your new key" });
  const key = await made.getByTestId("api-key").innerText();
  // Compared as booleans: a failed assertion must not print the key.
  expect(/^rvk_[A-Za-z0-9_-]{43}$/.test(key)).toBe(true);
  await made.getByRole("button", { name: "I have kept it" }).click();
  await made.getByRole("button", { name: "Close anyway" }).click();
  await expect(made).toHaveCount(0);
  expect((await phone.content()).includes(key)).toBe(false);

  // The guide, in the order a reseller would use it.
  const ids: Record<string, string> = {};
  const example = DOCS.find((d) => d.id === "make")!.body!.plan_id as string;
  const call = async (id: DocId) => {
    await phone.goto(`/reseller/api?tab=docs&page=${id}`);
    await phone.getByRole("button", { name: "Node", exact: true }).click();
    let code = await phone.getByTestId("api-sample").innerText();
    // PUBLIC_URL, when it is set, may not be reachable from here.
    code = code.replace(/fetch\("https?:\/\/[^/]+\/api\/v1/, `fetch("${origin}/api/v1`);
    for (const [from, to] of [[example, ids.plan], [SAMPLE_IDS.batchID, ids.batch], [SAMPLE_IDS.userID, ids.user], ["customer@example.com", `web-e2e-buyer-${stamp}@example.com`]] as const)
      if (to) code = code.replaceAll(from!, to);
    const program = code.replace("console.log((await r.json()).data)", "console.log(JSON.stringify((await r.json()).data))");
    expect(program).not.toBe(code);
    // Nginx limits requests per address, and the whole suite shares one: a
    // refused sample never reached the API, so it is safe to run again.
    for (let tries = 1; ; tries++) {
      try {
        const { stdout } = await run(process.execPath, ["--input-type=module", "-e", program], { env: { API_KEY: key }, timeout: 20_000 });
        return JSON.parse(stdout);
      } catch (e) {
        const why = (e as { stderr?: string }).stderr || (e as Error).message;
        if (tries === 5 || !why.includes('"rate_limited"')) throw new Error(`${id}: ${why}`.replaceAll(key, "rvk_…"));
        await phone.waitForTimeout(1000 * tries);
      }
    }
  };
  ids.plan = (await call("plans"))[0].plan_id;
  const cards = await call("make");
  expect(cards.numbers).toHaveLength(1);
  ids.batch = cards.batch.id;
  expect((await call("make")).numbers).toEqual(cards.numbers); // the same reference: the same card, paid once
  expect((await call("again")).cards[0].number).toBe(cards.numbers[0]);
  expect((await call("batch")).counts.not_active).toBe(1);
  ids.user = (await call("customer")).user_id;
  expect((await call("sell")).subscription.status).toBe("active");
  const wallet = await call("balance");
  const ledger = await call("ledger");
  expect(ledger[0].balance_after).toBe(wallet.balance_minor);
  expect(ledger.filter((x: { api_key_id: string | null }) => x.api_key_id)).toHaveLength(3);
  await phone.screenshot({ path: info.outputPath("api-docs-phone.png"), fullPage: true });

  // What the key bought, on the reseller's phone; then staff turn it off.
  await phone.goto("/reseller/api");
  await phone.getByText("Shop website").filter({ visible: true }).first().click();
  const detail = phone.getByRole("dialog", { name: "Shop website" });
  await expect(detail.getByText("1 card")).toBeVisible();
  await expect(detail.getByText("Sale")).toHaveCount(2);
  await phone.screenshot({ path: info.outputPath("api-key-phone.png") });
  await phone.keyboard.press("Escape");
  await expect(detail).toHaveCount(0);

  await staff.reload();
  await staff.getByRole("row").filter({ hasText: "Shop website" }).click();
  await staff.getByRole("dialog", { name: "Shop website" }).getByRole("button", { name: "Turn key off" }).click();
  await staff.getByRole("dialog", { name: /^Turn off/ }).getByRole("button", { name: "Turn key off" }).click();
  await expect(staff.getByRole("row").filter({ hasText: "Shop website" })).toContainText("Off");
  await expect(call("balance")).rejects.toThrow(/unauthenticated/);
}
