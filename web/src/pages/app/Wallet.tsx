import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronRight, Clock, Plus, X } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { moneyShort } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { recentRejected } from "@/lib/wallet";
import { Button, PageHeader, Panel, cx, useErrorText, useToast } from "@/ui";
import { AutoRenew } from "../wallet/AutoRenew";
import { TopUpDialog } from "../wallet/TopUpDialog";
import { useWallet } from "../wallet/data";
import { Failed, Moves } from "../wallet/parts";

const card = "rounded-[var(--radius-md)] border border-line bg-surface";

export default function Wallet() {
  const { t } = useTranslation();
  // The amount filled in, when the customer came for one.
  const [adding, setAdding] = useState<{ minor?: number } | null>(null);
  const { wallet, pending } = useWallet();
  const rejected = useQuery({
    queryKey: ["wallet", "topups", "rejected"],
    queryFn: () => unwrap(api.GET("/api/v1/wallet/topups", { params: { query: { status: "rejected", limit: 1 } } })).then((r) => r.data),
  });
  const moves = useBeforePages<Schemas["CustomerWalletTransaction"], number>(["wallet", "transactions"], (before, limit) =>
    unwrap(api.GET("/api/v1/wallet/transactions", { params: { query: { before, limit } } })).then((r) => r.data),
  20);
  const w = wallet.data;
  const no = recentRejected(rejected.data?.[0]);
  return (
    <>
      <PageHeader title={t("nav.wallet")} />
      <div className="grid max-w-2xl gap-4">
        <section className={card}>
          {!w && wallet.error ? (
            <Failed error={wallet.error} retry={wallet.refetch} />
          ) : (
            <div className="flex flex-wrap items-center justify-between gap-4 p-5" aria-busy={!w || undefined}>
              <div>
                <p className="text-[13px] text-muted">{t("wallet.balance")}</p>
                <p className="num text-[34px] leading-tight font-semibold" data-testid="balance">{w ? moneyShort(w.balance_minor, w.currency) : "…"}</p>
              </div>
              <div className="w-full sm:w-auto">
                <Button variant="primary" className="h-11 w-full sm:w-auto" disabled={!w?.topup.methods.length} onClick={() => setAdding({})}>
                  <Plus size={16} />
                  {t("wallet.add")}
                </Button>
              </div>
              {w && !w.topup.methods.length && <p className="w-full text-[13px] text-muted">{t("wallet.unavailable")}</p>}
            </div>
          )}
        </section>
        <AutoRenew offer={w?.topup} pending={pending} onTopUp={(minor) => setAdding({ minor })} noted />
        {pending.data?.map((x) => <TopupRow key={x.id} topup={x} />)}
        {no && <TopupRow topup={no} />}
        <Panel title={t("wallet.moves")} flush>
          <Moves list={moves} />
        </Panel>
        <Link to="/app/billing/history" className={cx(card, "flex items-center justify-between px-4 py-3 text-sm font-medium hover:bg-surface-2")}>
          {t("wallet.history")}
          <ChevronRight size={16} className="text-muted" aria-hidden />
        </Link>
      </div>
      {w && <TopUpDialog open={!!adding} onClose={() => setAdding(null)} offer={w.topup} startMinor={adding?.minor} />}
    </>
  );
}

/** A top-up that waits, or the latest one staff did not accept. */
function TopupRow({ topup }: { topup: Schemas["WalletTopup"] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const text = useErrorText();
  const waits = topup.status === "pending";
  const amount = moneyShort(topup.amount_minor, topup.currency);
  const method = t(`wallet.method.${topup.method}`);
  const cancel = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/wallet/topups/{topupID}/cancel", { params: { path: { topupID: topup.id } } })),
    onSuccess: () => toast(t("wallet.cancelled")),
    onError: (e) => toast(text(e), "danger"),
    // Refused: staff decided it meanwhile.
    onSettled: () => qc.invalidateQueries({ queryKey: ["wallet"] }),
  });
  return (
    <section role="status" className={cx(card, "flex items-center gap-3 px-4 py-3")}>
      <span className={cx("grid size-8 shrink-0 place-items-center rounded-full", waits ? "bg-warn-soft text-warn" : "bg-danger-soft text-danger")} aria-hidden>
        {waits ? <Clock size={16} /> : <X size={16} />}
      </span>
      <span className="min-w-0 flex-1">
        <span className="num block text-sm font-medium">{t(waits ? "wallet.pending" : "wallet.rejected", { amount })}</span>
        <span className="block text-[12.5px] break-words text-muted">
          {method} · {waits ? t("wallet.pendingHint") : topup.reject_reason}
        </span>
      </span>
      {waits && (
        <Button size="sm" variant="ghost" busy={cancel.isPending} onClick={() => cancel.mutate()}>
          {t("common.cancel")}
        </Button>
      )}
    </section>
  );
}
