import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { PrivacyPage } from "./TextPage";

const m = vi.hoisted(() => ({ GET: vi.fn() }));
vi.mock("@/api/client", async (importOriginal) => {
  const real = await importOriginal<typeof import("@/api/client")>();
  return { ...real, api: { GET: m.GET } };
});
const fail = (status: number, code: string) => Promise.resolve({ error: { error: { code, message: code, details: [], request_id: "r" } }, response: new Response(null, { status }) });

function show() {
  const router = createRouter({ routeTree: createRootRoute({ component: PrivacyPage }), history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retryDelay: 1 } } })}>
      <RouterProvider router={router as never} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  m.GET.mockReset();
  window.scrollTo = vi.fn();
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("The public privacy page", () => {
  it("shows the texts in the reader's language, or the other one", async () => {
    m.GET.mockResolvedValue({
      data: { data: { page: "privacy", version: 2, updated_at: "2026-12-20T10:00:00Z", sections: [
        { title: { en: "What we keep", bn: "যা রাখি" }, text: { en: "We keep:\n- your name\n- your plan", bn: null } },
      ] } },
      response: new Response(null, { status: 200 }),
    });
    show();
    expect(await screen.findByRole("heading", { level: 2, name: "What we keep" })).toBeTruthy();
    expect(screen.getAllByRole("listitem").map((x) => x.textContent)).toEqual(["your name", "your plan"]);
    expect(document.title).toBe("Privacy policy · RouteVPN");
    fireEvent.click(screen.getByRole("button", { name: "বাংলা" }));
    expect(await screen.findByRole("heading", { level: 2, name: "যা রাখি" })).toBeTruthy();
    expect(screen.getByText("your name").closest("[lang]")!.getAttribute("lang")).toBe("en");
  });

  it("says when the page is not written, without asking again", async () => {
    m.GET.mockImplementation(() => fail(404, "not_found"));
    show();
    expect(await screen.findByText("This page is not published yet.")).toBeTruthy();
    expect(m.GET).toHaveBeenCalledTimes(1);
  });

  it("offers another try when it cannot be loaded", async () => {
    m.GET.mockImplementation(() => fail(503, "unavailable"));
    show();
    expect(await screen.findByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.queryByText("This page is not published yet.")).toBeNull();
  });
});
