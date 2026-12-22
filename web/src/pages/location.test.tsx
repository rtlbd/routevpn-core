import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import "@/i18n";
import i18n from "i18next";
import { LocationNote, Origin, staleLocation } from "./location";

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();

beforeEach(() => {
  document.documentElement.lang = "en";
  void i18n.changeLanguage("en");
});
afterEach(() => cleanup());

describe("Origin", () => {
  it("shows a place and the address below it", () => {
    render(<Origin ip="203.0.113.7" country="BD" city="Dhaka" />);
    expect(screen.getByText("Dhaka, Bangladesh")).toBeTruthy();
    const ip = screen.getByText("203.0.113.7");
    expect(ip.getAttribute("translate")).toBe("no");
  });

  it("leaves the address out with showIp={false}", () => {
    render(<Origin ip="203.0.113.7" country="BD" city="Dhaka" showIp={false} />);
    expect(screen.queryByText("203.0.113.7")).toBeNull();
  });

  it("marks a connect through a node and shows the earlier place as last known", () => {
    render(<Origin ip="198.51.100.1" country="BD" city="Dhaka" viaNode at={ago(5)} />);
    expect(screen.getByText("Through VPN")).toBeTruthy();
    expect(screen.getByText(/^Last known: Dhaka, Bangladesh · 5 minutes ago$/)).toBeTruthy();
    expect(screen.queryByText("Dhaka, Bangladesh")).toBeNull();
  });

  it("says the location was not recorded for a connect through a node with no earlier place", () => {
    render(<Origin ip="198.51.100.1" country={null} city={null} viaNode />);
    expect(screen.getByText("Through VPN")).toBeTruthy();
    expect(screen.getByText("Location not recorded")).toBeTruthy();
  });

  it("says the location is unknown for an address without a place", () => {
    render(<Origin ip="203.0.113.7" country={null} city={null} />);
    expect(screen.getByText("Unknown location")).toBeTruthy();
  });

  it("shows only a dash with no address and no place", () => {
    const { container } = render(<Origin ip={null} country={null} city={null} />);
    expect(container.textContent).toBe("—");
  });

  it("adds the age to a stale place", () => {
    render(<Origin ip="203.0.113.7" country="BD" city={null} at={ago(30)} stale />);
    expect(screen.getByText(/^Last known: Bangladesh · 30 minutes ago$/)).toBeTruthy();
  });
});

describe("staleLocation", () => {
  it("is true only when the place is more than ten minutes older than the activity", () => {
    const seen = "2026-12-22T10:30:00Z";
    expect(staleLocation(seen, "2026-12-22T10:19:59Z")).toBe(true);
    expect(staleLocation(seen, "2026-12-22T10:20:00Z")).toBe(false);
    expect(staleLocation(seen, "2026-12-22T10:29:00Z")).toBe(false);
    expect(staleLocation(seen, null)).toBe(false);
  });
});

describe("LocationNote", () => {
  it("speaks to staff or to the customer", () => {
    render(<LocationNote />);
    expect(screen.getByText(/the request came through one of our nodes/)).toBeTruthy();
    cleanup();
    render(<LocationNote mine />);
    expect(screen.getByText(/With the VPN on, your location is not recorded/)).toBeTruthy();
  });
});
