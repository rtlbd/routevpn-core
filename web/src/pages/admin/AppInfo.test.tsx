import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { AppInfo } from "@/lib/appinfo";
import { ToastProvider } from "@/ui";
import AppInfoPage from "./AppInfo";

const m = vi.hoisted(() => ({ GET: vi.fn(), PUT: vi.fn(), perms: new Set<string>() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p) }) }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, PUT: m.PUT } };
});

const record = (generation: number, over: Partial<AppInfo["links"]> = {}): AppInfo => ({
  links: { renew: "https://routevpn.example/renew", support: null, faq: null, privacy: "https://routevpn.example/privacy", terms: null, website: null, ...over },
  about: { tagline: { en: "Fast and private", bn: "যেখানেই থাকুন" }, company: "Route Technologies" },
  login: { notice: null, banner: null },
  generation,
  updated_at: generation > 1 ? "2026-12-01T10:00:00Z" : null,
  updated_by: generation > 1 ? "8f0c2a4e-1b2c-4d5e-8f90-123456789abc" : null,
});

const ok = (data: unknown) => Promise.resolve({ data: { data }, response: new Response(null, { status: 200 }) });
const fail = (status: number, code: string, details: { field: string; reason: string }[] = []) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status }) });

function show() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <AppInfoPage />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

const saveButton = () => screen.getByRole("button", { name: "Save" });

beforeEach(() => {
  m.GET.mockReset();
  m.PUT.mockReset();
  m.perms.clear();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("App info page", () => {
  it("shows the values read-only with app:read", async () => {
    m.perms.add("app:read");
    m.GET.mockImplementation(() => ok(record(1)));
    show();
    const renew = await screen.findByRole("link", { name: "https://routevpn.example/renew" });
    expect(renew.getAttribute("href")).toBe("https://routevpn.example/renew");
    expect(renew.getAttribute("rel")).toBe("noopener noreferrer");
    expect(screen.getAllByText("Not set (hidden in the app)")).toHaveLength(4);
    expect(screen.getByText("যেখানেই থাকুন").getAttribute("lang")).toBe("bn");
    expect(screen.getByText(/These values are public/)).toBeTruthy();
    expect(screen.getByText(/needs the app:write permission/)).toBeTruthy();
    expect(screen.getByText("Generation 1. Not changed since setup.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit login screen" })).toBeNull();
  });

  it("shows a 422 under the field it names", async () => {
    m.perms.add("app:read").add("app:write");
    m.GET.mockImplementation(() => ok(record(2)));
    m.PUT.mockImplementation(() => fail(422, "validation_failed", [{ field: "links.privacy", reason: "must be an https:// URL" }]));
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    expect((saveButton() as HTMLButtonElement).disabled).toBe(true);
    const privacy = screen.getByLabelText("Privacy policy");
    fireEvent.change(privacy, { target: { value: "http://routevpn.example/privacy" } });
    fireEvent.click(saveButton());
    expect(await screen.findByText("must be an https:// URL")).toBeTruthy();
    expect(privacy.getAttribute("aria-invalid")).toBe("true");
    expect(m.PUT).toHaveBeenCalledWith("/api/v1/admin/app-info", {
      body: expect.objectContaining({ base_generation: 2, links: expect.objectContaining({ privacy: "http://routevpn.example/privacy", support: null }) }),
    });
    // The Core keeps the notice and the banner of a body without them.
    expect(m.PUT.mock.calls[0]![1].body).not.toHaveProperty("login");
  });

  it("loads the newer values after a 409 and saves on top of them", async () => {
    m.perms.add("app:read").add("app:write");
    m.GET.mockImplementationOnce(() => ok(record(2))).mockImplementation(() => ok(record(3, { renew: "https://routevpn.example/buy" })));
    m.PUT.mockImplementationOnce(() => fail(409, "conflict")).mockImplementation(() => ok(record(4, { renew: "https://routevpn.example/buy", faq: "https://routevpn.example/faq" })));
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("FAQ"), { target: { value: "https://routevpn.example/help" } });
    fireEvent.click(saveButton());

    expect(await screen.findByText(/The form now shows the latest values/)).toBeTruthy();
    expect((screen.getByLabelText("Renew a plan") as HTMLInputElement).value).toBe("https://routevpn.example/buy");
    expect((screen.getByLabelText("FAQ") as HTMLInputElement).value).toBe("");
    // Nothing to save until the edit is made again.
    expect((saveButton() as HTMLButtonElement).disabled).toBe(true);

    fireEvent.change(screen.getByLabelText("FAQ"), { target: { value: " https://routevpn.example/faq " } });
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(2));
    expect(m.PUT.mock.calls[1]![1].body).toMatchObject({ base_generation: 3, links: { renew: "https://routevpn.example/buy", faq: "https://routevpn.example/faq" } });
    expect(await screen.findByText("Saved. The app shows the new values the next time it checks.")).toBeTruthy();
    await waitFor(() => expect(screen.queryByLabelText("FAQ")).toBeNull());
    expect(screen.getByRole("link", { name: "https://routevpn.example/faq" })).toBeTruthy();
  });

  it("saves the login screen's notice with the links and texts as they were", async () => {
    m.perms.add("app:read").add("app:write");
    const base = record(2);
    const notice = { text: { en: "Maintenance tonight", bn: null }, url: null, ends_at: null };
    m.GET.mockImplementation(() => ok(base));
    m.PUT.mockImplementationOnce(() => fail(422, "validation_failed", [{ field: "login.banner.title", reason: "is required in at least one language" }]))
      .mockImplementation(() => ok({ ...record(3), login: { notice, banner: null } }));
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Edit login screen" }));
    expect((saveButton() as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(screen.getByLabelText("Text (English)"), { target: { value: "Maintenance tonight" } });
    fireEvent.change(screen.getByLabelText("Line below (English)"), { target: { value: "20% off" } });
    fireEvent.click(saveButton());
    expect(await screen.findByText("is required in at least one language")).toBeTruthy();
    expect(screen.getByLabelText("Title (English)").getAttribute("aria-invalid")).toBe("true");

    fireEvent.change(screen.getByLabelText("Line below (English)"), { target: { value: "" } });
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(2));
    expect(m.PUT.mock.calls[1]![1].body).toEqual({ base_generation: 2, links: base.links, about: base.about, login: { notice, banner: null } });
    expect(await screen.findByText("Maintenance tonight")).toBeTruthy();
    expect(screen.getByText("Showing")).toBeTruthy();
  });
});
