import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import type { AppInfo } from "@/lib/appinfo";
import { validateAppInfoSearch } from "@/lib/search";
import { ToastProvider } from "@/ui";
import AppInfoPage from "./AppInfo";

const m = vi.hoisted(() => ({ GET: vi.fn(), PUT: vi.fn(), perms: new Set<string>() }));

vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p) }) }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, PUT: m.PUT } };
});

const NOTICE = { text: { en: "Maintenance tonight", bn: "আজ রাতে মেইনটেন্যান্স" }, url: null, ends_at: null };
const EID = { style: "offer", icon: "moon", country_code: null, title: { en: "Eid offer", bn: null }, text: { en: "20% off", bn: "২০% ছাড়" }, url: null, ends_at: "2999-03-20T18:00:00Z" } as const;

const record = (generation: number, over: Partial<AppInfo> = {}): AppInfo => ({
  links: { renew: "https://routevpn.example/renew", support: null, faq: null, privacy: "https://routevpn.example/privacy", terms: null, website: null },
  about: { tagline: { en: "Fast and private", bn: "যেখানেই থাকুন" }, company: "Route Technologies" },
  login: { notice: NOTICE, banner: null },
  home: { banner: EID },
  generation,
  updated_at: generation > 1 ? "2026-12-01T10:00:00Z" : null,
  updated_by: generation > 1 ? "8f0c2a4e-1b2c-4d5e-8f90-123456789abc" : null,
  ...over,
});

const ok = (data: unknown) => Promise.resolve({ data: { data }, response: new Response(null, { status: 200 }) });
const fail = (status: number, code: string, details: { field: string; reason: string }[] = []) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status }) });

/** The page on a real router (same route ids), so that the URL and the leave check are the real ones. */
function show(search = "") {
  const root = createRootRoute({ component: Outlet });
  const authed = createRoute({ getParentRoute: () => root, id: "authed", component: Outlet });
  const admin = createRoute({ getParentRoute: () => authed, path: "/admin", component: Outlet });
  const page = createRoute({ getParentRoute: () => admin, path: "/app-info", validateSearch: validateAppInfoSearch, component: AppInfoPage });
  const other = createRoute({ getParentRoute: () => admin, path: "/users", component: () => <p>Other page</p> });
  const login = createRoute({ getParentRoute: () => root, path: "/login", component: () => <p>Signed out</p> });
  const router = createRouter({
    routeTree: root.addChildren([login, authed.addChildren([admin.addChildren([page, other])])]),
    history: createMemoryHistory({ initialEntries: [`/admin/app-info${search}`] }),
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <RouterProvider router={router as never} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return { router, go: (path: string) => act(async () => router.history.push(path)) };
}

const tab = (name: RegExp) => screen.getByRole("tab", { name });
const saveButton = () => screen.getByRole<HTMLButtonElement>("button", { name: "Save" });
const input = (label: string) => screen.getByLabelText<HTMLInputElement>(label);
const type = (label: string, value: string) => fireEvent.change(input(label), { target: { value } });
const phone = () => within(screen.getByRole("img"));
const body = (call = 0) => m.PUT.mock.calls[call]![1].body;

beforeEach(() => {
  m.GET.mockReset();
  m.PUT.mockReset();
  m.perms.clear();
  m.perms.add("app:read").add("app:write");
  m.GET.mockImplementation(() => ok(record(2)));
  window.scrollTo = vi.fn();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("App info tabs", () => {
  it("open from the URL and write it", async () => {
    const { router } = show("?tab=home");
    expect(await screen.findByLabelText("Title (English)")).toBeTruthy();
    expect(tab(/VPN page/).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("tabpanel").getAttribute("aria-labelledby")).toBe(tab(/VPN page/).id);
    fireEvent.click(tab(/About/));
    expect(await screen.findByLabelText("Company")).toBeTruthy();
    expect(router.state.location.search).toEqual({ tab: "about" });
    fireEvent.click(tab(/Links/));
    expect(await screen.findByLabelText("Support")).toBeTruthy();
    expect(router.state.location.searchStr).toBe("");
  });

  it("fall back to the links for an unknown tab", async () => {
    show("?tab=vpn");
    expect(await screen.findByLabelText("Support")).toBeTruthy();
    expect(tab(/Links/).getAttribute("aria-selected")).toBe("true");
  });

  it("move with the arrow keys", async () => {
    show();
    await screen.findByLabelText("Support");
    const links = tab(/Links/);
    links.focus();
    fireEvent.keyDown(links, { key: "ArrowLeft" });
    expect(document.activeElement).toBe(tab(/VPN page/));
    fireEvent.keyDown(tab(/VPN page/), { key: "ArrowRight" });
    expect(document.activeElement).toBe(links);
    fireEvent.keyDown(links, { key: "End" });
    expect(document.activeElement).toBe(tab(/VPN page/));
  });

  it("mark the screens that show something now", async () => {
    m.GET.mockImplementation(() => ok(record(2, { home: { banner: { ...EID, ends_at: "2020-01-01T00:00:00Z" } } })));
    show("?tab=home");
    await screen.findByLabelText("Title (English)");
    expect(tab(/Login screen/).textContent).toContain("showing now");
    // An ended banner is no longer shown.
    expect(tab(/VPN page/).textContent).not.toContain("showing now");
    expect(screen.getByText("Ended")).toBeTruthy();
    expect(phone().queryByText("Eid offer")).toBeNull();
  });
});

describe("App info saves", () => {
  it("the links without the login screen and the VPN page", async () => {
    m.PUT.mockImplementation(() => ok(record(3)));
    show();
    await screen.findByLabelText("Support");
    expect(saveButton().disabled).toBe(true);
    type("Support", "https://routevpn.example/faq ");
    fireEvent.click(saveButton());
    expect(await screen.findByText("Saved. The app shows the new values the next time it checks.")).toBeTruthy();
    const { links, about } = record(2);
    expect(body()).toEqual({ base_generation: 2, links: { ...links, support: "https://routevpn.example/faq" }, about });
    // The form follows the saved record; nothing is left to save.
    expect(input("Support").value).toBe("");
    expect(saveButton().disabled).toBe(true);
  });

  it("the texts with the links as they were", async () => {
    m.PUT.mockImplementation(() => ok(record(3)));
    show("?tab=about");
    await screen.findByLabelText("Company");
    expect(screen.getByText("18/100")).toBeTruthy();
    type("Company", " ");
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    const { links, about } = record(2);
    expect(body()).toEqual({ base_generation: 2, links, about: { ...about, company: null } });
  });

  it("the login screen without the VPN page, with the 422 under its field", async () => {
    m.PUT.mockImplementationOnce(() => fail(422, "validation_failed", [{ field: "login.banner.title", reason: "is required in at least one language" }]))
      .mockImplementation(() => ok(record(3)));
    show("?tab=login");
    await screen.findByLabelText("Line below (English)");
    type("Line below (English)", "20% off");
    fireEvent.click(saveButton());
    expect(await screen.findByText("is required in at least one language")).toBeTruthy();
    expect(input("Title (Bangla)").getAttribute("aria-invalid")).toBe("true");
    expect(screen.queryByRole("alert")).toBeNull();

    type("Title (English)", "Sale");
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(2));
    const { links, about } = record(2);
    expect(body(1)).toEqual({
      base_generation: 2, links, about,
      login: { notice: NOTICE, banner: { style: "offer", icon: null, country_code: null, title: { en: "Sale", bn: null }, text: { en: "20% off", bn: null }, url: null, ends_at: null } },
    });
  });

  it("the VPN page without the login screen", async () => {
    m.PUT.mockImplementation(() => ok(record(3)));
    show("?tab=home");
    await screen.findByLabelText("Colour");
    type("Colour", "news");
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    const { links, about } = record(2);
    expect(body()).toEqual({ base_generation: 2, links, about, home: { banner: { ...EID, style: "news" } } });
  });

  it("a removed banner as null, only after Save", async () => {
    m.PUT.mockImplementation(() => ok(record(3, { home: { banner: null } })));
    show("?tab=home");
    expect(await screen.findByText("Showing")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove Banner" }));
    expect(input("Title (English)").value).toBe("");
    expect(screen.getByText("Removed here. Save to take it off the app.")).toBeTruthy();
    expect(m.PUT).not.toHaveBeenCalled();
    fireEvent.click(saveButton());
    await waitFor(() => expect(screen.queryByText("Removed here. Save to take it off the app.")).toBeNull());
    expect(body().home).toEqual({ banner: null });
    expect(tab(/VPN page/).textContent).not.toContain("showing now");
  });

  it("nothing while an end time is half typed", async () => {
    m.PUT.mockImplementation(() => ok(record(3)));
    show("?tab=home");
    await screen.findByLabelText("Ends");
    // What a browser does when only the hour is cleared: the value is "", but not valid.
    type("Ends", "");
    const check = vi.spyOn(input("Ends"), "checkValidity").mockImplementation(() => {
      fireEvent.invalid(input("Ends"));
      return false;
    });
    fireEvent.click(saveButton());
    expect(await screen.findByText("Complete the date and time, or clear the field.")).toBeTruthy();
    expect(document.activeElement).toBe(input("Ends"));
    expect(m.PUT).not.toHaveBeenCalled();

    check.mockRestore();
    type("Ends", "2998-01-01T10:00");
    expect(screen.queryByText("Complete the date and time, or clear the field.")).toBeNull();
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    expect(body().home.banner.ends_at).toBe(new Date("2998-01-01T10:00").toISOString().replace(".000Z", "Z"));
  });

  it("no removal while a save is on its way", async () => {
    let answer = (_: unknown) => {};
    m.PUT.mockImplementation(() => new Promise((r) => (answer = r)));
    show("?tab=home");
    await screen.findByLabelText("Colour");
    type("Colour", "news");
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    expect(screen.getByRole<HTMLButtonElement>("button", { name: "Remove Banner" }).disabled).toBe(true);
    answer(await ok(record(3)));
    await waitFor(() => expect(screen.getByRole<HTMLButtonElement>("button", { name: "Remove Banner" }).disabled).toBe(false));
  });

  it("on top of the newer values after a 409", async () => {
    const newer = record(3, { links: { ...record(3).links, renew: "https://routevpn.example/buy" } });
    m.GET.mockReset();
    m.GET.mockImplementationOnce(() => ok(record(2))).mockImplementation(() => ok(newer));
    m.PUT.mockImplementationOnce(() => fail(409, "conflict")).mockImplementation(() => ok({ ...newer, generation: 4 }));
    show();
    await screen.findByLabelText("Support");
    type("Support", "https://routevpn.example/help");
    fireEvent.click(saveButton());
    expect(await screen.findByText(/The form now shows the latest values/)).toBeTruthy();
    expect(input("Renew a plan").value).toBe("https://routevpn.example/buy");
    expect(input("Support").value).toBe("");
    // Nothing to save until the edit is made again.
    expect(saveButton().disabled).toBe(true);
    type("Support", "https://routevpn.example/faq");
    fireEvent.click(saveButton());
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(2));
    expect(body(1)).toMatchObject({ base_generation: 3, links: { renew: "https://routevpn.example/buy", support: "https://routevpn.example/faq" } });
    await waitFor(() => expect(screen.queryByText(/The form now shows the latest values/)).toBeNull());
  });

  it("offers a retry when the newer values cannot be loaded", async () => {
    m.GET.mockReset();
    m.GET.mockImplementationOnce(() => ok(record(2))).mockImplementationOnce(() => fail(500, "internal_error")).mockImplementation(() => ok(record(3)));
    m.PUT.mockImplementation(() => fail(409, "conflict"));
    show();
    await screen.findByLabelText("Support");
    type("Support", "https://routevpn.example/help");
    fireEvent.click(saveButton());
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByText(/The form now shows the latest values/)).toBeTruthy();
    expect(input("Support").value).toBe("");
  });
});

describe("App info unsaved changes", () => {
  it("ask before the tab changes", async () => {
    const { router } = show();
    await screen.findByLabelText("Support");
    type("Support", "https://routevpn.example/faq");
    fireEvent.click(tab(/About/));
    expect(await screen.findByRole("dialog", { name: "Leave without saving?" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(input("Support").value).toBe("https://routevpn.example/faq");
    expect(router.state.location.searchStr).toBe("");

    fireEvent.click(tab(/About/));
    fireEvent.click(await screen.findByRole("button", { name: "Discard changes" }));
    expect(await screen.findByLabelText("Company")).toBeTruthy();
    fireEvent.click(tab(/Links/));
    expect((await screen.findByLabelText<HTMLInputElement>("Support")).value).toBe("");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("ask before leaving the page, but not on a sign-out", async () => {
    const { go } = show();
    await screen.findByLabelText("Support");
    type("Support", "https://routevpn.example/faq");
    await go("/admin/users");
    expect(await screen.findByRole("dialog", { name: "Leave without saving?" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await go("/login");
    expect(await screen.findByText("Signed out")).toBeTruthy();
  });

  it("do not ask when only spaces changed", async () => {
    show("?tab=about");
    await screen.findByLabelText("Company");
    type("Company", "  Route Technologies ");
    expect(saveButton().disabled).toBe(true);
    fireEvent.click(tab(/Links/));
    expect(await screen.findByLabelText("Support")).toBeTruthy();
  });
});

describe("App info read-only", () => {
  it("shows the values without Save or Remove", async () => {
    m.perms.delete("app:write");
    m.GET.mockImplementation(() => ok(record(1)));
    show("?tab=home");
    expect((await screen.findByLabelText<HTMLInputElement>("Title (English)")).readOnly).toBe(true);
    expect(screen.getByLabelText<HTMLSelectElement>("Colour").disabled).toBe(true);
    expect(screen.getByText(/needs the app:write permission/)).toBeTruthy();
    expect(screen.getByText("Not changed since setup")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Remove/ })).toBeNull();
    fireEvent.click(tab(/Links/));
    expect((await screen.findByLabelText<HTMLInputElement>("Renew a plan")).value).toBe("https://routevpn.example/renew");
    expect(input("Renew a plan").readOnly).toBe(true);
  });
});

describe("App info preview", () => {
  it("follows the form in both languages, with the other language for an empty text", async () => {
    show("?tab=home");
    await screen.findByLabelText("Title (English)");
    expect(phone().getByText("Eid offer")).toBeTruthy();
    expect(phone().getByText("20% off")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "বাংলা" }));
    expect(phone().getByText("কানেক্টেড নয়")).toBeTruthy();
    expect(phone().getByText("Eid offer")).toBeTruthy();
    expect(phone().getByText("২০% ছাড়")).toBeTruthy();
    type("Title (Bangla)", "ঈদ অফার");
    expect(phone().getByText("ঈদ অফার")).toBeTruthy();
    type("Title (Bangla)", "");
    type("Title (English)", " ");
    // No title: the app shows no banner.
    expect(phone().queryByText("২০% ছাড়")).toBeNull();
  });

  it("shows the notice and the country's letters for a flag", async () => {
    show("?tab=login");
    await screen.findByLabelText("Title (English)");
    expect(phone().getByText("Maintenance tonight")).toBeTruthy();
    type("Title (English)", "Japan is live");
    type("Picture", "flag");
    type("Country code", "jp");
    expect(phone().getByText("JP")).toBeTruthy();
    expect(screen.getByText("Japan")).toBeTruthy();
  });
});
