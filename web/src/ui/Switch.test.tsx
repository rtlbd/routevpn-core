import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { Switch } from "./Switch";

afterEach(() => cleanup());

it("is a labelled switch that shows what it is given", () => {
  const onChange = vi.fn();
  const { rerender } = render(<Switch label="Alerts" hint="By email." checked={false} onChange={onChange} />);
  const s = screen.getByRole("switch", { name: "Alerts" });
  expect(document.getElementById(s.getAttribute("aria-describedby")!)!.textContent).toBe("By email.");
  fireEvent.click(s);
  expect(onChange).toHaveBeenLastCalledWith(true);
  expect(s.getAttribute("aria-checked")).toBe("false");
  rerender(<Switch label="Alerts" checked onChange={onChange} />);
  expect(s.getAttribute("aria-checked")).toBe("true");
  fireEvent.click(screen.getByText("Alerts"));
  expect(onChange).toHaveBeenLastCalledWith(false);
});

it("keeps the focus and ignores clicks while busy", () => {
  const onChange = vi.fn();
  render(<Switch label="Alerts" checked busy onChange={onChange} />);
  const s = screen.getByRole("switch");
  s.focus();
  expect(document.activeElement).toBe(s);
  fireEvent.click(s);
  expect(onChange).not.toHaveBeenCalled();
});
