import type { ReactNode } from "react";
import { cx } from "./cx";

/** A bordered section. The only container style in the app. */
export function Panel({
  title,
  actions,
  children,
  className,
  flush,
}: {
  title?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  /** No inner padding (tables, lists). */
  flush?: boolean;
}) {
  return (
    <section className={cx("rounded-[var(--radius-md)] border border-line bg-surface", className)}>
      {(title || actions) && (
        <header className="flex min-h-12 flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2.5">
          {title && <h2 className="text-[13px] font-semibold uppercase tracking-[0.06em] text-ink-2">{title}</h2>}
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </header>
      )}
      <div className={flush ? undefined : "p-4"}>{children}</div>
    </section>
  );
}

export function PageHeader({
  title,
  description,
  actions,
  back,
  inline,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  back?: ReactNode;
  /** One short action: beside the title on phones too. */
  inline?: boolean;
}) {
  return (
    <div className={cx("mb-5 flex justify-between gap-3", inline ? "items-center" : "flex-col sm:flex-row sm:items-end")}>
      <div className="min-w-0">
        {back}
        <h1 className="text-xl font-semibold tracking-tight sm:text-[22px]">{title}</h1>
        {description && <p className="mt-1 max-w-prose text-sm text-muted">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
    </div>
  );
}

/** A labelled figure. No trend arrows: the API has no history to back them. */
export function Stat({ label, value, sub, tone }: { label: ReactNode; value: ReactNode; sub?: ReactNode; tone?: "danger" | "warn" }) {
  return (
    <div className="min-w-0 px-4 py-3.5">
      <div className="text-[12px] font-medium uppercase tracking-[0.06em] text-muted">{label}</div>
      <div className={cx("num mt-1 truncate text-[22px] font-semibold leading-tight", tone === "danger" && "text-danger", tone === "warn" && "text-warn")}>
        {value}
      </div>
      {sub && <div className="mt-0.5 truncate text-[13px] text-muted">{sub}</div>}
    </div>
  );
}

/**
 * A row of stats separated by hairlines; wraps to two columns on phones,
 * where an odd last stat takes the full width.
 */
export function StatRow({ children, cols }: { children: ReactNode; cols?: 4 }) {
  if (cols === 4) {
    // Rows of four from md up, for pages with more stats than fit one line.
    return (
      <div className="grid grid-cols-2 [&>*:last-child:nth-child(odd)]:col-span-2 md:[&>*:last-child:nth-child(odd)]:col-span-1 rounded-[var(--radius-md)] border border-line bg-surface md:grid-cols-4 [&>*:nth-child(n+3)]:border-t [&>*:nth-child(n+3)]:border-line md:[&>*:nth-child(-n+4)]:border-t-0 [&>*:nth-child(even)]:border-l [&>*:nth-child(even)]:border-line md:[&>*:nth-child(4n+3)]:border-l md:[&>*:nth-child(4n+3)]:border-line">
        {children}
      </div>
    );
  }
  return (
    <div className="grid grid-cols-2 [&>*:last-child:nth-child(odd)]:col-span-2 md:[&>*:last-child:nth-child(odd)]:col-span-1 divide-line rounded-[var(--radius-md)] border border-line bg-surface md:auto-cols-fr md:grid-flow-col md:grid-cols-none md:divide-x [&>*:nth-child(n+3)]:border-t [&>*:nth-child(n+3)]:border-line md:[&>*:nth-child(n+3)]:border-t-0 [&>*:nth-child(even)]:border-l [&>*:nth-child(even)]:border-line md:[&>*:nth-child(even)]:border-l-0">
      {children}
    </div>
  );
}

/** Key/value list for detail views. */
export function DefList({ items }: { items: [ReactNode, ReactNode][] }) {
  return (
    <dl className="divide-y divide-line">
      {items.map(([k, v], i) => (
        <div key={i} className="grid grid-cols-[minmax(7rem,38%)_1fr] gap-3 py-2.5 text-sm first:pt-0 last:pb-0">
          <dt className="text-muted">{k}</dt>
          <dd className="min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

export function Empty({ title, children, action }: { title: ReactNode; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-start gap-2 px-4 py-8 sm:items-center sm:text-center">
      <p className="font-medium">{title}</p>
      {children && <p className="max-w-sm text-sm text-muted">{children}</p>}
      {action && <div className="mt-2">{action}</div>}
    </div>
  );
}
