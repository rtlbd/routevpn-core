import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, num } from "@/lib/format";
import { useBeforePages } from "@/lib/paging";
import { download } from "@/lib/wg";
import { Button, Copy, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, LoadMore, PageHeader, Panel, Select } from "@/ui";
import { codesCsv } from "../reseller/Vouchers";
import { ActionButton } from "./common";

export default function Vouchers() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [creating, setCreating] = useState(false);
  const plans = useQuery({ queryKey: ["admin", "plans"], queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data) });
  const batches = useBeforePages<Schemas["VoucherBatch"], string>(["admin", "batches"], (before, limit) =>
    unwrap(api.GET("/api/v1/admin/voucher-batches", { params: { query: { before, limit } } })).then((r) => r.data),
  );
  const planName = (id: string) => plans.data?.find((p) => p.id === id)?.name ?? id.slice(0, 8);
  return (
    <>
      <PageHeader title={t("nav.vouchers")} description={t("adminVouchers.lead")} actions={can("vouchers:write") && <Button variant="primary" onClick={() => setCreating(true)}>{t("adminVouchers.create")}</Button>} />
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
            { key: "who", header: t("adminVouchers.issuedBy"), cell: (b) => (b.reseller_id ? t("adminVouchers.reseller") : t("adminVouchers.staff")) },
            { key: "c", header: t("reseller.count"), numeric: true, cell: (b) => num(b.count) },
            { key: "r", header: t("status.redeemed"), numeric: true, cell: (b) => num(b.redeemed) },
            { key: "a", header: t("status.available"), numeric: true, cell: (b) => num(b.available) },
            { key: "e", header: t("reseller.expires"), cell: (b) => (b.revoked_at ? t("status.revoked") : date(b.expires_at)) },
            {
              key: "x",
              header: <span className="sr-only">{t("common.actions")}</span>,
              cell: (b) =>
                !b.revoked_at &&
                b.available > 0 &&
                can("vouchers:write") && (
                  <ActionButton size="sm" variant="danger" label={t("admin.revoke")} title={t("adminVouchers.revoke")} body={t("adminVouchers.revokeBody")} reason
                    action={(reason) => unwrap(api.POST("/api/v1/admin/voucher-batches/{batchID}/revoke", { params: { path: { batchID: b.id } }, body: { reason } }))}
                    invalidate={[["admin", "batches"]]} />
                ),
            },
          ]}
          empty={<Empty title={t("reseller.noBatches")} />}
          footer={<LoadMore hasMore={!!batches.hasNextPage} loading={batches.isFetchingNextPage} onClick={() => void batches.fetchNextPage()} />}
        />
      </Panel>
      {creating && plans.data && <CreateBatch plans={plans.data} onClose={() => setCreating(false)} />}
    </>
  );
}

function CreateBatch({ plans, onClose }: { plans: Schemas["Plan"][]; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const active = plans.filter((p) => p.status === "active");
  const [planId, setPlanId] = useState(active[0]?.id ?? "");
  const [count, setCount] = useState("10");
  const [expires, setExpires] = useState(() => {
    const d = new Date();
    d.setMonth(d.getMonth() + 6);
    return d.toISOString().slice(0, 10);
  });
  const [note, setNote] = useState("");
  const m = useMutation({
    mutationFn: () =>
      unwrap(api.POST("/api/v1/admin/voucher-batches", { body: { plan_id: planId, count: Number(count), expires_at: new Date(expires + "T23:59:59").toISOString(), ...(note.trim() ? { note: note.trim() } : {}) } })).then((r) => r.data),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["admin", "batches"] }),
  });
  const fe = fieldErrors(m.error);
  const b = m.data;
  if (b?.codes) {
    const codes = b.codes;
    return (
      <Dialog open onOpenChange={(o) => !o && onClose()} title={t("reseller.codesTitle", { count: codes.length })} wide>
        <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("reseller.codesOnce")}</p>
        <ol className="mt-3 grid max-h-72 grid-cols-1 gap-y-1 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13px] sm:grid-cols-2">
          {codes.map((c) => <li key={c}>{c}</li>)}
        </ol>
        <div className="mt-3 flex flex-wrap items-center gap-3">
          <Button variant="primary" onClick={() => download(`vouchers-${b.id.slice(0, 8)}.csv`, codesCsv(codes, plans.find((p) => p.id === b.plan_id)?.name ?? "", b.expires_at))}>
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
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("adminVouchers.create")}>
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); m.mutate(); }}>
        <Field label={t("overview.plan")} error={fe.plan_id}>
          {(p) => (
            <Select {...p} value={planId} onChange={(e) => setPlanId(e.target.value)}>
              {active.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
            </Select>
          )}
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("reseller.count")} error={fe.count}>{(p) => <Input {...p} type="number" min={1} max={1000} value={count} onChange={(e) => setCount(e.target.value)} required />}</Field>
          <Field label={t("reseller.expires")} error={fe.expires_at}>{(p) => <Input {...p} type="date" value={expires} onChange={(e) => setExpires(e.target.value)} required />}</Field>
        </div>
        <Field label={t("reseller.note")} error={fe.note}>{(p) => <Input {...p} value={note} onChange={(e) => setNote(e.target.value)} maxLength={500} />}</Field>
        {!Object.keys(fe).length && <ErrorNote error={m.error} />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending}>{t("adminVouchers.create")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
