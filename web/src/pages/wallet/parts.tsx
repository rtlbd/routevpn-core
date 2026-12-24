import { ArrowDownLeft, ArrowUpRight } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { dayMonth, moneyShort } from "@/lib/format";
import { Button, Empty, ErrorNote, LoadMore, cx } from "@/ui";

/** One of a few choices as a button; the chosen one is ink. */
export function Choice({ on, onClick, children }: { on: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={on}
      onClick={onClick}
      className={cx("num h-10 rounded-[var(--radius)] border text-sm font-medium", on ? "border-ink bg-ink text-bg" : "border-line-strong bg-surface text-ink-2 hover:bg-surface-2")}
    >
      {children}
    </button>
  );
}

/** A label with its figure on the right, inside a `<dl>`. */
export function Line({ k, children }: { k: ReactNode; children: ReactNode }) {
  return (
    <div className="flex justify-between gap-4 py-2 text-sm">
      <dt className="text-muted">{k}</dt>
      <dd className="num min-w-0 text-right font-medium break-words">{children}</dd>
    </div>
  );
}

type Move = Schemas["CustomerWalletTransaction"] | Schemas["AdminCustomerWalletTransaction"];

function MoveRow({ m, owner }: { m: Move; owner?: string }) {
  const { t } = useTranslation();
  const staff = "actor_id" in m ? m : undefined;
  const automatic = m.automatic && m.kind === "purchase";
  const notes: ReactNode[] = [];
  if (m.method) notes.push(t(`wallet.method.${m.method}`));
  else if (m.plan_name) notes.push(m.plan_name);
  // The API writes "Adjustment: <reason>".
  else if (staff && m.kind === "adjustment") notes.push(staff.description.replace(/^Adjustment: /, ""));
  notes.push(dayMonth(m.created_at));
  if (staff)
    notes.push(
      automatic ? (
        t("audit.actorType.system")
      ) : staff.actor_email ? (
        <span title={staff.actor_email}>{staff.actor_email.split("@")[0]}</span>
      ) : staff.actor_id && staff.actor_id === owner ? (
        t("wallet.byCustomer")
      ) : (
        t("audit.actorType.system")
      ),
    );
  const into = m.amount_minor > 0;
  return (
    <li className="flex items-center gap-3 px-4 py-2.5">
      <span className={cx("grid size-8 shrink-0 place-items-center rounded-full", into ? "bg-signal-soft text-signal" : "bg-surface-2 text-ink-2")} aria-hidden>
        {into ? <ArrowDownLeft size={16} /> : <ArrowUpRight size={16} />}
      </span>
      <span className="min-w-0 flex-1">
        <span className="block text-sm font-medium">{automatic ? t("wallet.auto.title") : t(`wallet.kind.${m.kind}`)}</span>
        <span className="block text-[12.5px] break-words text-muted">
          {notes.map((n, i) => (
            <span key={i}>
              {i > 0 && " · "}
              {n}
            </span>
          ))}
        </span>
      </span>
      <span className={cx("num text-sm font-semibold", into && "text-signal")}>{(into ? "+" : "−") + moneyShort(Math.abs(m.amount_minor), m.currency)}</span>
    </li>
  );
}

/** A wallet's ledger, newest first. `owner`: the customer's ID, on staff pages. */
export function Moves({
  list,
  owner,
}: {
  list: { rows: Move[] | undefined; isLoading: boolean; error: unknown; refetch: () => unknown; hasNextPage: boolean; isFetchingNextPage: boolean; fetchNextPage: () => unknown };
  owner?: string;
}) {
  const { t } = useTranslation();
  return (
    <>
      {list.isLoading && <p className="px-4 py-4 text-sm text-muted">{t("common.loading")}</p>}
      {!!list.error && <Failed error={list.error} retry={list.refetch} />}
      {list.rows && !list.rows.length && <Empty title={t("wallet.noMoves")} />}
      {!!list.rows?.length && (
        <ul className="divide-y divide-line">
          {list.rows.map((m) => (
            <MoveRow key={m.id} m={m} owner={owner} />
          ))}
        </ul>
      )}
      <LoadMore hasMore={list.hasNextPage} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />
    </>
  );
}

export function Failed({ error, retry }: { error: unknown; retry: () => unknown }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col items-start gap-3 p-4">
      <ErrorNote error={error} className="w-full" />
      <Button size="sm" onClick={() => void retry()}>
        {t("common.retry")}
      </Button>
    </div>
  );
}
