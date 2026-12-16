import { ArrowDown, ArrowUp, ArrowUpDown } from "lucide-react";
import { useId, useMemo, useState, type KeyboardEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { cx } from "./cx";
import { Button } from "./Button";
import { ErrorNote } from "./ErrorNote";

type SortValue = string | number | null | undefined;

export interface Column<T> {
  key: string;
  header: ReactNode;
  cell: (row: T) => ReactNode;
  /** Right-aligned, tabular figures. */
  numeric?: boolean;
  /** Shown as the title line of the card on phones. */
  primary?: boolean;
  /** Left out of the phone card. */
  desktopOnly?: boolean;
  className?: string;
  /**
   * Makes the column sortable by this value. Only for lists that are loaded
   * in full: sorting one page of a paginated list would misrepresent it.
   */
  sort?: (row: T) => SortValue;
  /** Plain-text name for the phone sort menu, when `header` is not a string. */
  sortLabel?: string;
}

type Sort = { key: string; dir: "asc" | "desc" };

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

/** Compares two sort values; empty values always go last. */
function compare(a: SortValue, b: SortValue, dir: Sort["dir"]): number {
  const ea = a == null || a === "";
  const eb = b == null || b === "";
  if (ea || eb) return ea === eb ? 0 : ea ? 1 : -1;
  const r = typeof a === "number" && typeof b === "number" ? a - b : collator.compare(String(a), String(b));
  return dir === "asc" ? r : -r;
}

/**
 * A table on wide screens and a list of compact cards on phones: the
 * primary column becomes the card's title, the rest a two-column list.
 *
 * States: skeleton rows while the first load runs, the API error (with a
 * retry) instead of a misleading empty list, then the rows or `empty`.
 */
export function DataTable<T>({
  rows,
  columns,
  rowKey,
  onRowClick,
  empty,
  loading,
  error,
  onRetry,
  defaultSort,
  footer,
  card,
}: {
  rows: T[] | undefined;
  columns: Column<T>[];
  rowKey: (row: T) => string;
  /**
   * Makes each row open something. On phones the whole card is then a
   * <button>, so the cells of a clickable table must not hold buttons or links.
   */
  onRowClick?: (row: T) => void;
  empty?: ReactNode;
  loading?: boolean;
  /** The query's error. Shown in place of the list, or above stale rows. */
  error?: unknown;
  onRetry?: () => void;
  defaultSort?: Sort;
  footer?: ReactNode;
  /**
   * The body of a row's phone card, in place of the primary column and the
   * two-column list (for lists whose rows read better as a compact summary).
   */
  card?: (row: T) => ReactNode;
}) {
  const { t } = useTranslation();
  const sortId = useId();
  const [sort, setSort] = useState<Sort | null>(defaultSort ?? null);
  const sortCol = sort ? columns.find((c) => c.key === sort.key && c.sort) : undefined;
  const sorted = useMemo(() => {
    if (!rows || !sort || !sortCol?.sort) return rows;
    const by = sortCol.sort;
    return rows
      .map((r, i) => ({ r, i, v: by(r) }))
      .sort((x, y) => compare(x.v, y.v, sort.dir) || x.i - y.i)
      .map((x) => x.r);
  }, [rows, sort, sortCol]);

  if (loading && !rows) return <Skeleton columns={columns} />;

  const failed = error ? (
    <div className="flex flex-col items-start gap-3 px-4 py-4">
      <ErrorNote error={error} className="w-full" />
      {onRetry && (
        <Button size="sm" onClick={onRetry}>
          {t("common.retry")}
        </Button>
      )}
    </div>
  ) : null;

  if (!sorted || sorted.length === 0) {
    if (failed) return failed;
    return <>{empty ?? <div className="px-4 py-8 text-sm text-muted">{t("common.none")}</div>}</>;
  }

  const primary = columns.find((c) => c.primary) ?? columns[0]!;
  const rest = columns.filter((c) => c !== primary && !c.desktopOnly);
  const clickable = !!onRowClick;
  const sortable = columns.filter((c) => c.sort && (c.sortLabel || typeof c.header === "string"));

  const toggle = (key: string) =>
    setSort((s) => (s?.key !== key ? { key, dir: "asc" } : s.dir === "asc" ? { key, dir: "desc" } : null));
  const onRowKey = (e: KeyboardEvent<HTMLTableRowElement>, r: T) => {
    // Only the row itself: keys pressed on a button or link inside it are theirs.
    if (e.target !== e.currentTarget || (e.key !== "Enter" && e.key !== " ")) return;
    e.preventDefault();
    onRowClick?.(r);
  };

  return (
    <>
      {failed}
      <div className="hidden overflow-x-auto md:block">
        <table className="w-full border-collapse text-sm">
          <thead>
            <tr className="border-b border-line text-left">
              {columns.map((c) => {
                const active = sort?.key === c.key;
                return (
                  <th
                    key={c.key}
                    scope="col"
                    aria-sort={c.sort ? (active ? (sort!.dir === "asc" ? "ascending" : "descending") : "none") : undefined}
                    className={cx(
                      "px-4 py-2.5 text-[12px] font-medium uppercase tracking-[0.06em] text-muted whitespace-nowrap",
                      c.numeric && "text-right",
                      c.className,
                    )}
                  >
                    {c.sort ? (
                      <button
                        type="button"
                        onClick={() => toggle(c.key)}
                        className={cx(
                          "-mx-1 inline-flex items-center gap-1 rounded-[var(--radius-sm)] px-1 uppercase tracking-[0.06em] hover:text-ink",
                          active && "text-ink",
                        )}
                      >
                        {c.header}
                        {active ? (
                          sort!.dir === "asc" ? <ArrowUp size={13} aria-hidden /> : <ArrowDown size={13} aria-hidden />
                        ) : (
                          <ArrowUpDown size={13} className="opacity-50" aria-hidden />
                        )}
                      </button>
                    ) : (
                      c.header
                    )}
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {sorted.map((r) => (
              <tr
                key={rowKey(r)}
                onClick={clickable ? () => onRowClick(r) : undefined}
                onKeyDown={clickable ? (e) => onRowKey(e, r) : undefined}
                tabIndex={clickable ? 0 : undefined}
                className={cx(
                  "border-b border-line last:border-0",
                  clickable && "cursor-pointer hover:bg-surface-2 focus-visible:bg-surface-2 focus-visible:-outline-offset-2",
                )}
              >
                {columns.map((c) => (
                  <td key={c.key} className={cx("px-4 py-2.5 align-middle", c.numeric && "num text-right whitespace-nowrap", c.className)}>
                    {c.cell(r)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {sortable.length > 0 && (
        <div className="flex items-center gap-2 border-b border-line px-4 py-2 md:hidden">
          <label className="text-[13px] text-muted" htmlFor={sortId}>
            {t("table.sortBy")}
          </label>
          <select
            id={sortId}
            className="h-8 min-w-0 flex-1 rounded-[var(--radius)] border border-line-strong bg-surface px-2 text-[13.5px]"
            value={sort ? `${sort.key}:${sort.dir}` : ""}
            onChange={(e) => {
              const [key, dir] = e.target.value.split(":");
              setSort(key ? { key, dir: dir === "desc" ? "desc" : "asc" } : null);
            }}
          >
            <option value="">{t("table.defaultOrder")}</option>
            {sortable.flatMap((c) => {
              const label = c.sortLabel ?? String(c.header);
              return [
                <option key={`${c.key}:asc`} value={`${c.key}:asc`}>{`${label} · ${t("table.ascending")}`}</option>,
                <option key={`${c.key}:desc`} value={`${c.key}:desc`}>{`${label} · ${t("table.descending")}`}</option>,
              ];
            })}
          </select>
        </div>
      )}
      <ul className="divide-y divide-line md:hidden">
        {sorted.map((r) => {
          const body = card ? (
            card(r)
          ) : (
            <>
              <div className="mb-1.5 font-medium [&_.text-muted]:font-normal">{primary.cell(r)}</div>
              <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13.5px]">
                {rest.map((c) => (
                  <div key={c.key} className="contents">
                    <dt className="text-muted">{c.header}</dt>
                    <dd className={cx("min-w-0 text-right break-words", c.numeric && "num")}>{c.cell(r)}</dd>
                  </div>
                ))}
              </dl>
            </>
          );
          return (
            <li key={rowKey(r)}>
              {clickable ? (
                <button type="button" onClick={() => onRowClick(r)} className="block w-full px-4 py-3 text-left active:bg-surface-2">
                  {body}
                </button>
              ) : (
                <div className="px-4 py-3">{body}</div>
              )}
            </li>
          );
        })}
      </ul>
      {footer}
    </>
  );
}

const BAR_WIDTHS = ["w-32", "w-20", "w-24", "w-16", "w-28"];

/** Placeholder rows shaped like the real ones, so the layout does not jump. */
function Skeleton<T>({ columns }: { columns: Column<T>[] }) {
  const { t } = useTranslation();
  const bar = (i: number, extra?: string) => (
    <span className={cx("block h-3 rounded-[var(--radius-sm)] bg-surface-2 motion-safe:animate-pulse", BAR_WIDTHS[i % BAR_WIDTHS.length], extra)} />
  );
  return (
    <div aria-busy="true">
      <span role="status" className="sr-only">
        {t("common.loading")}
      </span>
      <div className="hidden md:block" aria-hidden>
        <table className="w-full border-collapse text-sm">
          <thead>
            <tr className="border-b border-line text-left">
              {columns.map((c) => (
                <th
                  key={c.key}
                  className={cx("px-4 py-2.5 text-[12px] font-medium uppercase tracking-[0.06em] text-muted whitespace-nowrap", c.numeric && "text-right")}
                >
                  {c.header}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {[0, 1, 2, 3, 4].map((r) => (
              <tr key={r} className="border-b border-line last:border-0">
                {columns.map((c, i) => (
                  <td key={c.key} className="px-4 py-3.5">
                    {bar(r + i, c.numeric ? "ml-auto" : undefined)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ul className="divide-y divide-line md:hidden" aria-hidden>
        {[0, 1, 2].map((r) => (
          <li key={r} className="flex flex-col gap-2.5 px-4 py-3.5">
            {bar(r, "h-3.5")}
            {bar(r + 2)}
            {bar(r + 3)}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** "Load more" for cursor-paginated lists. */
export function LoadMore({ hasMore, loading, onClick }: { hasMore: boolean; loading: boolean; onClick: () => void }) {
  const { t } = useTranslation();
  if (!hasMore) return null;
  return (
    <div className="border-t border-line p-3 text-center">
      <Button size="sm" variant="ghost" busy={loading} onClick={onClick}>
        {t("common.loadMore")}
      </Button>
    </div>
  );
}
