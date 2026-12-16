import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@/i18n";
import i18n from "i18next";
import { DataTable, type Column } from "./Table";

type Row = { id: string; name: string; load: number | null };

const rows: Row[] = [
  { id: "a", name: "beta", load: 5 },
  { id: "b", name: "alpha", load: null },
  { id: "c", name: "node-10", load: 20 },
  { id: "d", name: "node-9", load: 1 },
];

const columns: Column<Row>[] = [
  { key: "name", header: "Name", primary: true, sort: (r) => r.name, cell: (r) => r.name },
  { key: "load", header: "Load", numeric: true, sort: (r) => r.load, cell: (r) => r.load ?? "—" },
  { key: "plain", header: "Plain", cell: () => "x" },
];

// Desktop and phone layouts are both in the DOM (CSS decides which shows), so
// assertions look inside the table.
const table = () => within(screen.getByRole("table"));
const names = () =>
  table()
    .getAllByRole("row")
    .slice(1)
    .map((r) => r.querySelector("td")?.textContent);

afterEach(() => cleanup());
void i18n.changeLanguage("en");

describe("DataTable", () => {
  it("keeps the API order until a column is sorted, then cycles asc, desc, off", () => {
    render(<DataTable rows={rows} columns={columns} rowKey={(r) => r.id} />);
    expect(names()).toEqual(["beta", "alpha", "node-10", "node-9"]);

    const header = table().getByRole("button", { name: /Name/ });
    fireEvent.click(header);
    // Numeric collation: node-9 before node-10.
    expect(names()).toEqual(["alpha", "beta", "node-9", "node-10"]);
    expect(table().getByRole("columnheader", { name: /Name/ }).getAttribute("aria-sort")).toBe("ascending");

    fireEvent.click(header);
    expect(names()).toEqual(["node-10", "node-9", "beta", "alpha"]);
    expect(table().getByRole("columnheader", { name: /Name/ }).getAttribute("aria-sort")).toBe("descending");

    fireEvent.click(header);
    expect(names()).toEqual(["beta", "alpha", "node-10", "node-9"]);
  });

  it("renders a custom phone card in place of the primary column and field list", () => {
    const { container } = render(<DataTable rows={rows.slice(0, 2)} columns={columns} rowKey={(r) => r.id} card={(r) => <span data-testid="card">{`card ${r.name}`}</span>} />);
    const cards = screen.getAllByTestId("card").map((c) => c.textContent);
    expect(cards).toEqual(["card beta", "card alpha"]);
    // The desktop table keeps its columns.
    expect(names()).toEqual(["beta", "alpha"]);
    // No two-column field list on the phone cards.
    expect(container.querySelectorAll("li dl")).toHaveLength(0);
  });

  it("puts empty values last in both directions", () => {
    render(<DataTable rows={rows} columns={columns} rowKey={(r) => r.id} />);
    const header = table().getByRole("button", { name: /Load/ });
    fireEvent.click(header);
    expect(names()).toEqual(["node-9", "beta", "node-10", "alpha"]);
    fireEvent.click(header);
    expect(names()).toEqual(["node-10", "beta", "node-9", "alpha"]);
  });

  it("does not make unsortable columns buttons", () => {
    render(<DataTable rows={rows} columns={columns} rowKey={(r) => r.id} />);
    expect(table().queryByRole("button", { name: /Plain/ })).toBeNull();
    expect(table().getByRole("columnheader", { name: "Plain" }).hasAttribute("aria-sort")).toBe(false);
  });

  it("sorts from the phone select", () => {
    render(<DataTable rows={rows} columns={columns} rowKey={(r) => r.id} />);
    fireEvent.change(screen.getByLabelText(i18n.t("table.sortBy")), { target: { value: "load:desc" } });
    expect(names()).toEqual(["node-10", "beta", "node-9", "alpha"]);
  });

  it("opens a row with Enter or Space, but not keys pressed inside it", () => {
    const open = vi.fn();
    render(
      <DataTable
        rows={rows}
        columns={[...columns, { key: "act", header: "Act", cell: () => <span tabIndex={0} data-testid="inner">inner</span> }]}
        rowKey={(r) => r.id}
        onRowClick={open}
      />,
    );
    const first = table().getAllByRole("row")[1]!;
    expect(first.tabIndex).toBe(0);
    fireEvent.keyDown(first, { key: "Enter" });
    fireEvent.keyDown(first, { key: " " });
    fireEvent.keyDown(first, { key: "a" });
    expect(open).toHaveBeenCalledTimes(2);
    expect(open).toHaveBeenCalledWith(rows[0]);

    // Focusable content, not a control: a clickable row is a <button> on phones.
    fireEvent.keyDown(within(first).getByTestId("inner"), { key: "Enter" });
    expect(open).toHaveBeenCalledTimes(2);
  });

  it("leaves rows out of the tab order when they are not clickable", () => {
    render(<DataTable rows={rows} columns={columns} rowKey={(r) => r.id} />);
    expect(table().getAllByRole("row")[1]!.hasAttribute("tabindex")).toBe(false);
  });

  it("shows a skeleton while the first page loads", () => {
    const { container } = render(<DataTable rows={undefined} loading columns={columns} rowKey={(r) => r.id} />);
    expect(screen.getByRole("status").textContent).toBe(i18n.t("common.loading"));
    expect(container.querySelector("[aria-busy=true]")).not.toBeNull();
  });

  it("shows the error with a retry in place of the empty state", () => {
    const retry = vi.fn();
    render(<DataTable rows={undefined} error={new Error("boom")} onRetry={retry} columns={columns} rowKey={(r) => r.id} empty="nothing" />);
    expect(screen.queryByText("nothing")).toBeNull();
    expect(screen.getByText(i18n.t("errors.internal_error"))).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: i18n.t("common.retry") }));
    expect(retry).toHaveBeenCalledOnce();
  });

  it("keeps stale rows visible under the error", () => {
    render(<DataTable rows={rows} error={new Error("boom")} columns={columns} rowKey={(r) => r.id} />);
    expect(screen.getByText(i18n.t("errors.internal_error"))).toBeTruthy();
    expect(names()).toHaveLength(4);
  });
});
