import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { cx } from "./cx";
import { Button } from "./Button";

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
}

/**
 * A table on wide screens and a list of compact cards on phones: the
 * primary column becomes the card's title, the rest a two-column list.
 */
export function DataTable<T>({
  rows,
  columns,
  rowKey,
  onRowClick,
  empty,
  loading,
  footer,
}: {
  rows: T[] | undefined;
  columns: Column<T>[];
  rowKey: (row: T) => string;
  onRowClick?: (row: T) => void;
  empty?: ReactNode;
  loading?: boolean;
  footer?: ReactNode;
}) {
  const { t } = useTranslation();
  if (loading && !rows) {
    return <div className="px-4 py-8 text-sm text-muted">{t("common.loading")}</div>;
  }
  if (!rows || rows.length === 0) {
    return <>{empty ?? <div className="px-4 py-8 text-sm text-muted">{t("common.none")}</div>}</>;
  }
  const primary = columns.find((c) => c.primary) ?? columns[0]!;
  const rest = columns.filter((c) => c !== primary && !c.desktopOnly);
  const clickable = !!onRowClick;
  return (
    <>
      <div className="hidden overflow-x-auto md:block">
        <table className="w-full border-collapse text-sm">
          <thead>
            <tr className="border-b border-line text-left">
              {columns.map((c) => (
                <th
                  key={c.key}
                  scope="col"
                  className={cx(
                    "px-4 py-2.5 text-[12px] font-medium uppercase tracking-[0.06em] text-muted whitespace-nowrap",
                    c.numeric && "text-right",
                    c.className,
                  )}
                >
                  {c.header}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr
                key={rowKey(r)}
                onClick={clickable ? () => onRowClick(r) : undefined}
                className={cx("border-b border-line last:border-0", clickable && "cursor-pointer hover:bg-surface-2")}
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
      <ul className="divide-y divide-line md:hidden">
        {rows.map((r) => {
          const body = (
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
