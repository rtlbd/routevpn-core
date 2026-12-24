import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "@/i18n";
import { OFFER, ok, show } from "../../wallet/testing";
import { DangerPanel } from "./DangerPanel";

const m = vi.hoisted(() => ({ GET: vi.fn() }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ signOut: () => {}, profile: { id: "me", kind: "email" } }) }));
vi.mock("@/api/client", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/api/client")>()), api: { GET: m.GET } }));

beforeEach(() => i18n.changeLanguage("en"));
afterEach(() => cleanup());

describe("deleting one's account", () => {
  const open = (balance_minor: number) => {
    m.GET.mockReset().mockImplementation(() => ok({ balance_minor, currency: "BDT", topup: OFFER }));
    show(<DangerPanel />);
    fireEvent.click(screen.getByRole("button", { name: /^Delete/ }));
  };
  it("warns that the balance is lost", async () => {
    open(55_000);
    expect(await screen.findByText("You will lose the ৳550 in your wallet.")).toBeTruthy();
  });
  it("says nothing about an empty wallet", async () => {
    open(0);
    await waitFor(() => expect(m.GET).toHaveBeenCalled());
    expect(screen.queryByText(/in your wallet/)).toBeNull();
  });
});
