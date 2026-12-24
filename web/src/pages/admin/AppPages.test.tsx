import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { validateAppInfoSearch } from "@/lib/search";
import type { Section, TextPage } from "@/lib/textpages";
import { ToastProvider } from "@/ui";
import AppInfoPage from "./AppInfo";

const m = vi.hoisted(() => ({ GET: vi.fn(), PUT: vi.fn(), perms: new Set<string>() }));
vi.mock("@/auth/session", () => ({ useAuth: () => ({ can: (p: string) => m.perms.has(p) }) }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET, PUT: m.PUT } };
});

const section = (title: string, text = `About ${title}`): Section => ({ title: { en: title, bn: null }, text: { en: text, bn: null } });
const FAQ = [section("One"), section("Two"), section("Three")];
const page = (name: TextPage["page"], sections: Section[], generation = 2): TextPage => ({ page: name, sections, generation, updated_at: "2026-12-20T10:00:00Z", updated_by: null });
let stored: TextPage[];

const ok = (data: unknown) => Promise.resolve({ data: { data }, response: new Response(null, { status: 200 }) });
const fail = (status: number, code: string, details: { field: string; reason: string }[] = []) =>
  Promise.resolve({ error: { error: { code, message: code, details, request_id: "req-1" } }, response: new Response(null, { status }) });

function show(search = "?tab=pages") {
  const root = createRootRoute({ component: Outlet });
  const authed = createRoute({ getParentRoute: () => root, id: "authed", component: Outlet });
  const admin = createRoute({ getParentRoute: () => authed, path: "/admin", component: Outlet });
  const info = createRoute({ getParentRoute: () => admin, path: "/app-info", validateSearch: validateAppInfoSearch, component: AppInfoPage });
  const router = createRouter({
    routeTree: root.addChildren([authed.addChildren([admin.addChildren([info])])]),
    history: createMemoryHistory({ initialEntries: [`/admin/app-info${search}`] }),
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })}>
      <ToastProvider>
        <RouterProvider router={router as never} />
      </ToastProvider>
    </QueryClientProvider>,
  );
  return router;
}

const button = (name: string | RegExp) => screen.getByRole<HTMLButtonElement>("button", { name });
const titles = () => within(screen.getByRole("tabpanel")).getAllByRole("listitem").map((li) => li.querySelector("[aria-expanded]")!.textContent);
const input = (label: string) => screen.getByLabelText<HTMLInputElement>(label);
const type = (label: string, value: string) => fireEvent.change(input(label), { target: { value } });
const sent = (call = 0) => m.PUT.mock.calls[call]![1];

beforeEach(() => {
  stored = [page("faq", FAQ), page("privacy", [], 1), page("terms", [section("Use")])];
  m.GET.mockReset().mockImplementation((path: string) => (path === "/api/v1/admin/app-pages" ? ok(stored) : fail(500, "internal_error")));
  m.PUT.mockReset().mockImplementation((_: string, { params, body }) => ok({ ...page(params.path.page, body.sections, body.base_generation + 1) }));
  m.perms.clear();
  m.perms.add("app:read").add("app:write");
  window.scrollTo = vi.fn();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("Text pages", () => {
  it("open from the URL, each with its public address once written", async () => {
    const router = show("?tab=pages&page=terms");
    await screen.findByText("Use");
    expect(button("Terms of service").getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByRole("link", { name: "Public page" }).getAttribute("href")).toBe("/terms");
    fireEvent.click(button("Privacy policy"));
    expect(await screen.findByText(/Not written yet/)).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Public page" })).toBeNull();
    expect(router.state.location.search).toEqual({ tab: "pages", page: "privacy" });
  });

  it("save one page with the new section, and keep the others", async () => {
    show();
    await screen.findByText("One");
    expect(button("Save").disabled).toBe(true);
    fireEvent.click(button("Add a question"));
    expect(document.activeElement).toBe(input("Question (Bangla)"));
    type("Question (Bangla)", " চার ");
    type("Answer (English)", "- a\n- b");
    fireEvent.click(button("Save"));
    await waitFor(() => expect(m.PUT).toHaveBeenCalledTimes(1));
    expect(m.PUT.mock.calls[0]![0]).toBe("/api/v1/admin/app-pages/{page}");
    expect(sent().params.path.page).toBe("faq");
    expect(sent().body).toEqual({ base_generation: 2, sections: [...FAQ, { title: { en: null, bn: "চার" }, text: { en: "- a\n- b", bn: null } }] });
    await waitFor(() => expect(button("Save").disabled).toBe(true));
    expect(titles()).toEqual(["One", "Two", "Three", "চার"]);
    fireEvent.click(button("Terms of service"));
    expect(await screen.findByText("Use")).toBeTruthy();
  });

  it("move with the arrow keys, and the focus and the open section move along", async () => {
    show();
    fireEvent.click(await screen.findByRole("button", { name: "One" }));
    const grip = button('Move "One"');
    grip.focus();
    fireEvent.keyDown(grip, { key: "ArrowUp" });
    expect(titles()).toEqual(["One", "Two", "Three"]);
    fireEvent.keyDown(grip, { key: "ArrowDown" });
    expect(titles()).toEqual(["Two", "One", "Three"]);
    expect(document.activeElement).toBe(button('Move "One"'));
    expect(input("Question (English)").value).toBe("One");
    expect(screen.getByText('"One" is now 2 of 3.')).toBeTruthy();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(sent().body.sections).toEqual([FAQ[1], FAQ[0], FAQ[2]]));
  });

  it("move by dragging the grip, only at the drop", async () => {
    show();
    await screen.findByText("One");
    const rows = within(screen.getByRole("tabpanel")).getAllByRole("listitem");
    // jsdom has no layout: rows of 50 px, below the edge that scrolls.
    rows.forEach((li, i) => (li.getBoundingClientRect = () => ({ top: 200 + 50 * i, height: 50 }) as DOMRect));
    window.scrollBy = vi.fn();
    const grip = button('Move "One"');
    grip.setPointerCapture = vi.fn();
    fireEvent.pointerDown(grip, { button: 0, clientY: 225 });
    fireEvent.pointerMove(grip, { clientY: 290 });
    expect(titles()).toEqual(["One", "Two", "Three"]);
    fireEvent.pointerUp(grip, { clientY: 345 });
    expect(titles()).toEqual(["Two", "Three", "One"]);
    // A drop on its own place changes nothing.
    fireEvent.pointerDown(grip, { button: 0, clientY: 325 });
    fireEvent.pointerUp(grip, { clientY: 330 });
    expect(titles()).toEqual(["Two", "Three", "One"]);
  });

  it("take a page off by deleting its sections", async () => {
    show("?tab=pages&page=terms");
    fireEvent.click(await screen.findByRole("button", { name: "Use" }));
    fireEvent.click(button("Delete"));
    expect(screen.getByText(/Not written yet/)).toBeTruthy();
    fireEvent.click(button("Save"));
    await waitFor(() => expect(sent().body).toEqual({ base_generation: 2, sections: [] }));
  });

  it("open the section the Core refused and show why", async () => {
    m.PUT.mockImplementation(() => fail(422, "validation_failed", [{ field: "sections.1.text", reason: "is required in at least one language" }]));
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Two" }));
    type("Answer (English)", "");
    fireEvent.click(button("Two"));
    fireEvent.click(button("Save"));
    expect(await screen.findByText("is required in at least one language")).toBeTruthy();
    expect(input("Question (English)").value).toBe("Two");
    expect(button(/^Two/).textContent).toContain("Needs a change");
  });

  it("load the newer page after a conflict", async () => {
    show();
    fireEvent.click(await screen.findByRole("button", { name: "One" }));
    type("Question (English)", "Mine");
    stored = [page("faq", [section("Theirs")], 3), ...stored.slice(1)];
    m.PUT.mockImplementation(() => fail(409, "conflict"));
    fireEvent.click(button("Save"));
    expect(await screen.findByText(/Someone else changed these values.*now shows the latest/)).toBeTruthy();
    expect(titles()).toEqual(["Theirs"]);
  });

  it("ask before another page takes an unsaved one away", async () => {
    show();
    fireEvent.click(await screen.findByRole("button", { name: "One" }));
    type("Question (English)", "Uno");
    fireEvent.click(button("Terms of service"));
    expect(await screen.findByRole("dialog", { name: "Leave without saving?" })).toBeTruthy();
    fireEvent.click(button("Keep editing"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(input("Question (English)").value).toBe("Uno");
  });

  it("only show the texts without app:write", async () => {
    m.perms.delete("app:write");
    show();
    fireEvent.click(await screen.findByRole("button", { name: "One" }));
    expect(input("Question (English)").readOnly).toBe(true);
    for (const name of [/^Move/, "Delete", "Save", "Add a question"]) expect(screen.queryByRole("button", { name })).toBeNull();
  });
});
