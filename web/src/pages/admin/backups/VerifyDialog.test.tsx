import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { ToastProvider } from "@/ui";
import { VerifyDialog } from "./VerifyDialog";

const m = vi.hoisted(() => ({ POST: vi.fn() }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { POST: m.POST } };
});

const ok = (data: unknown, status = 202) => Promise.resolve({ data: { data }, response: new Response(null, { status }) });
const fail = (status: number, code: string) =>
  Promise.resolve({ error: { error: { code, message: code, details: [], request_id: "req-1" } }, response: new Response(null, { status }) });

const KEY = "AGE-SECRET-KEY-1" + "Q".repeat(58);
const DUMPS = [
  { name: "routevpn-20261216T034500Z", bytes: 1000, encrypted: true, modified_at: "2026-12-16T03:45:10Z" },
  { name: "routevpn-20261215T034500Z", bytes: 900, encrypted: false, modified_at: "2026-12-15T03:45:10Z" },
];
const DEST = { id: "d-1", name: "RouteS3", provider: "garage", endpoint: "https://s3.example.test", bucket: "b", prefix: "p", region: "garage", access_key_id: "GK", enabled: true };

function show(target: { source: "local" | "destination"; destinationId?: string; dump: string }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const onClose = vi.fn();
  const onStarted = vi.fn();
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        {/* @ts-expect-error a partial destination is enough here */}
        <VerifyDialog target={target} dumps={DUMPS} destinations={[DEST]} onClose={onClose} onStarted={onStarted} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return { onClose, onStarted };
}

const fill = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const submit = () => fireEvent.click(screen.getByRole("button", { name: "Start test restore" }));

beforeEach(() => {
  m.POST.mockReset();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("Test restore dialog", () => {
  it("asks for the key of an encrypted dump and sends only the fields a test restore takes", async () => {
    m.POST.mockImplementation(() => ok({ id: "op-1", kind: "verify_logical", status: "queued" }));
    const { onClose, onStarted } = show({ source: "local", dump: DUMPS[0]!.name });
    expect(screen.getByText(/not touched/)).toBeTruthy();
    fill("Password", "pw");
    fill("Authenticator code", "123456");
    submit();
    expect(await screen.findByText("Required: these backups are encrypted.")).toBeTruthy();
    expect(m.POST).not.toHaveBeenCalled();

    fill("Age identity", ` ${KEY}\n`);
    submit();
    await waitFor(() => expect(onStarted).toHaveBeenCalled());
    expect(m.POST).toHaveBeenCalledWith("/api/v1/admin/backups/verifications", {
      body: { source: "local", dump: DUMPS[0]!.name, password: "pw", code: "123456", age_identity: KEY },
    });
    expect(onClose).toHaveBeenCalled();
  });

  it("needs no key for a plain dump, and clears a wrong code", async () => {
    m.POST.mockImplementation(() => fail(401, "invalid_mfa_code"));
    show({ source: "local", dump: DUMPS[1]!.name });
    fill("Password", "pw");
    fill("Authenticator code", "000000");
    submit();
    expect(await screen.findByText("That code is not right. Codes change every 30 seconds.")).toBeTruthy();
    expect(m.POST.mock.calls[0]![1]).toEqual({ body: { source: "local", dump: DUMPS[1]!.name, password: "pw", code: "000000" } });
    await waitFor(() => expect((screen.getByLabelText("Authenticator code") as HTMLInputElement).value).toBe(""));
  });

  it("sends the destination of an off-host copy, whose key is required", async () => {
    m.POST.mockImplementation(() => ok({ id: "op-2", kind: "verify_logical", status: "queued" }));
    show({ source: "destination", destinationId: "d-1", dump: "routevpn-20261101T034500Z" });
    expect(screen.getByText("RouteS3")).toBeTruthy();
    fill("Age identity", KEY);
    fill("Password", "pw");
    fill("Authenticator code", "654321");
    submit();
    await waitFor(() => expect(m.POST).toHaveBeenCalled());
    expect(m.POST.mock.calls[0]![1]).toEqual({
      body: { source: "destination", destination_id: "d-1", dump: "routevpn-20261101T034500Z", password: "pw", code: "654321", age_identity: KEY },
    });
  });
});
