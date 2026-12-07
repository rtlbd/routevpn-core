import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { date, money, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { download } from "@/lib/wg";
import { Button, Copy, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, LoadMore, PageHeader, Panel, Select } from "@/ui";
import { useAccount, usePlans } from "./data";

export function codesCsv(codes: string[], plan: string, expires: string) {
  return "code,plan,expires\n" + codes.map((c) => `${c},${plan.replace(/[,\n"]/g, " ")},${expires.slice(0, 10)}`).join("\n") + "\n";
}

export default function Vouchers() {
  const { t } = useTranslation();
  const plans = usePlans();
  const [buying, setBuying] = useState(false);
  const batches = useBeforePages<Schemas["VoucherBatch"], string>(["reseller", "batches"], (before, limit) =>
    unwrap(api.GET("/api/v1/reseller/voucher-batches", { params: { query: { before, limit } } })).then((r) => r.data),
  );
  const planName = (id: string) => plans.data?.find((p) => p.plan_id === id)?.plan_name ?? id.slice(0, 8);
  return (
    <>
      <PageHeader
        title={t("nav.vouchers")}
        description={t("reseller.vouchersLead")}
        actions={
          <Button variant="primary" onClick={() => setBuying(true)}>
            {t("reseller.buyBatch")}
          </Button>
        }
      />
      <Panel flush>
        <DataTable
          rows={batches.rows}
          loading={batches.isLoading}
          rowKey={(b) => b.id}
          columns={[
            {
              key: "plan",
              header: t("overview.plan"),
              primary: true,
              cell: (b) => (
                <span className="flex flex-col">
                  <span className="font-medium">{planName(b.plan_id)}</span>
                  {b.note && <span className="text-[12.5px] text-muted">{b.note}</span>}
                </span>
              ),
            },
            { key: "created", header: t("reseller.bought"), cell: (b) => date(b.created_at) },
            { key: "count", header: t("reseller.count"), numeric: true, cell: (b) => num(b.count) },
            { key: "red", header: t("status.redeemed"), numeric: true, cell: (b) => num(b.redeemed) },
            { key: "av", header: t("status.available"), numeric: true, cell: (b) => num(b.available) },
            { key: "exp", header: t("reseller.expires"), cell: (b) => (b.revoked_at ? t("status.revoked") : date(b.expires_at)) },
          ]}
          empty={<Empty title={t("reseller.noBatches")}>{t("reseller.noBatchesBody")}</Empty>}
          footer={<LoadMore hasMore={!!batches.hasNextPage} loading={batches.isFetchingNextPage} onClick={() => void batches.fetchNextPage()} />}
        />
      </Panel>
      {buying && <BuyBatch onClose={() => setBuying(false)} />}
    </>
  );
}

const inMonths = (n: number) => {
  const d = new Date();
  d.setMonth(d.getMonth() + n);
  return d.toISOString().slice(0, 10);
};

function BuyBatch({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const plans = usePlans();
  const acct = useAccount();
  const active = (plans.data ?? []).filter((p) => p.plan_status === "active");
  const [planId, setPlanId] = useState("");
  const [count, setCount] = useState("10");
  const [expires, setExpires] = useState(inMonths(6));
  const [note, setNote] = useState("");
  const plan = active.find((p) => p.plan_id === (planId || active[0]?.plan_id));
  const n = Math.max(0, Math.floor(Number(count) || 0));
  const cur = acct.data?.currency ?? "BDT";
  const total = plan ? plan.wholesale_minor * n : 0;
  const m = useMutation({
    mutationFn: () =>
      unwrap(
        api.POST("/api/v1/reseller/voucher-batches", {
          body: { plan_id: plan!.plan_id, count: n, expires_at: new Date(expires + "T23:59:59").toISOString(), ...(note.trim() ? { note: note.trim() } : {}) },
        }),
      ).then((r) => r.data.batch),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["reseller"] }),
  });
  const fe = fieldErrors(m.error);
  const batch = m.data;
  if (batch?.codes) {
    const codes = batch.codes;
    return (
      <Dialog open onOpenChange={(o) => !o && onClose()} title={t("reseller.codesTitle", { count: codes.length })} wide>
        <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("reseller.codesOnce")}</p>
        <ol className="mt-3 grid max-h-72 grid-cols-1 gap-y-1 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13px] sm:grid-cols-2">
          {codes.map((c) => (
            <li key={c}>{c}</li>
          ))}
        </ol>
        <div className="mt-3 flex flex-wrap items-center gap-3">
          <Button variant="primary" onClick={() => download(`vouchers-${batch.id.slice(0, 8)}.csv`, codesCsv(codes, plan?.plan_name ?? "", batch.expires_at))}>
            {t("reseller.downloadCsv")}
          </Button>
          <Copy value={codes.join("\n")} display={t("account.copyAll")} className="font-sans text-sm" />
        </div>
        <DialogActions>
          <Button onClick={onClose}>{t("account.codesSaved")}</Button>
        </DialogActions>
      </Dialog>
    );
  }
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("reseller.buyBatch")} description={t("reseller.buyBatchLead")}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("overview.plan")} error={fe.plan_id}>
          {(p) => (
            <Select {...p} value={plan?.plan_id ?? ""} onChange={(e) => setPlanId(e.target.value)} required>
              {active.map((x) => (
                <option key={x.plan_id} value={x.plan_id}>
                  {x.plan_name} · {money(x.wholesale_minor, cur)}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("reseller.count")} error={fe.count}>
            {(p) => <Input {...p} type="number" min={1} max={1000} inputMode="numeric" value={count} onChange={(e) => setCount(e.target.value)} required />}
          </Field>
          <Field label={t("reseller.expires")} error={fe.expires_at}>
            {(p) => <Input {...p} type="date" min={inMonths(0)} value={expires} onChange={(e) => setExpires(e.target.value)} required />}
          </Field>
        </div>
        <Field label={t("reseller.note")} hint={t("reseller.noteHint")} error={fe.note}>
          {(p) => <Input {...p} value={note} onChange={(e) => setNote(e.target.value)} maxLength={500} />}
        </Field>
        {plan && (
          <div className="flex items-baseline justify-between border-t border-line pt-3 text-sm">
            <span className="text-muted">{t("reseller.totalFromWallet")}</span>
            <span className={`num text-base font-semibold ${acct.data && total > acct.data.balance_minor ? "text-danger" : ""}`}>{money(total, cur)}</span>
          </div>
        )}
        {!Object.keys(fe).length && <ErrorNote error={m.error} />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending} disabled={!plan || n < 1}>
            {t("reseller.buy")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
