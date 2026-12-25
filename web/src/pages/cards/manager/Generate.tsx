import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy as CopyIcon, Download, Plus } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { money, num } from "@/lib/format";
import { RequestKey } from "@/lib/wallet";
import { Button, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, Select, useToast } from "@/ui";
import { serialText, type CardSheet, type ExportFormat } from "../export";
import { groupNumber } from "./CardActions";
import { saveSheet, type Mode } from "./shared";

/** The name of a batch made without one. English and short, as it is
 *  printed on the cards: "Single 23 Dec 2026 14:35". */
export function autoBatchName(count: number, at = new Date()): string {
  const day = new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric" }).format(at);
  const time = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(at);
  return `${count === 1 ? "Single" : "Batch"} ${day} ${time}`;
}

/** One new card: its number, large, to copy and send to the customer. */
function SingleCard({ sheet }: { sheet: CardSheet }) {
  const { t } = useTranslation();
  const [copy, setCopy] = useState<"idle" | "done" | "failed">("idle");
  const number = sheet.cards[0]!.number;
  const doCopy = () => {
    // navigator.clipboard exists only in a secure context.
    const clip = navigator.clipboard as Clipboard | undefined;
    if (!clip) return setCopy("failed");
    clip.writeText(number).then(
      () => setCopy("done"),
      () => setCopy("failed"),
    );
  };
  return (
    <div className="flex flex-col gap-3">
      <div className="rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-5 text-center">
        <p className="font-mono text-[24px] font-medium tracking-wide select-all">{groupNumber(number)}</p>
        <p className="mt-1.5 text-[13px] text-ink-2">
          {sheet.planName} · {t("cards.days", { count: sheet.planDays })}
        </p>
      </div>
      <Button variant="primary" className="h-11" onClick={doCopy}>
        {copy === "done" ? <Check className="size-4" aria-hidden /> : <CopyIcon className="size-4" aria-hidden />}
        {copy === "done" ? t("cards.numberCopied") : t("cards.copyNumber")}
      </Button>
      <p aria-live="polite" className={copy === "failed" ? "text-[13px] text-warn" : "sr-only"}>
        {copy === "failed" ? t("people.copyFailed") : copy === "done" ? t("cards.numberCopied") : ""}
      </p>
    </div>
  );
}

export function Generate({ mode, defaultReseller }: { mode: Mode; defaultReseller: string }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const admin = mode === "admin";
  const [name, setName] = useState("");
  const [count, setCount] = useState("100");
  const [planId, setPlanId] = useState("");
  const [resellerId, setResellerId] = useState(defaultReseller);
  const [format, setFormat] = useState<ExportFormat>("pdf");
  const [result, setResult] = useState<{ sheet: CardSheet; id: string; pending: boolean; selfApproved: boolean; repeated: boolean } | null>(null);
  const [open, setOpen] = useState(false);
  const [exporting, setExporting] = useState(false);
  useEffect(() => setResellerId(defaultReseller), [defaultReseller]);

  const canIssueToReseller = admin && can("resellers:write") && can("resellers:read");
  // Staff: the plans; a reseller (or staff issuing to one): the reseller's offered plans with wholesale prices.
  const adminPlans = useQuery({
    queryKey: ["admin", "plans"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/plans")).then((r) => r.data),
    enabled: admin,
  });
  const resellers = useQuery({
    queryKey: ["admin", "resellers"],
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { limit: 200 } } })).then((r) => r.data),
    enabled: canIssueToReseller,
  });
  const offered = useQuery({
    queryKey: admin ? ["admin", "resellers", resellerId, "plans"] : ["reseller", "plans"],
    queryFn: () =>
      admin
        ? unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/plans", { params: { path: { resellerID: resellerId } } })).then((r) => r.data)
        : unwrap(api.GET("/api/v1/reseller/plans")).then((r) => r.data),
    enabled: !admin || !!resellerId,
  });
  const account = useQuery({
    queryKey: ["reseller", "account"],
    queryFn: () => unwrap(api.GET("/api/v1/reseller/account")).then((r) => r.data),
    enabled: !admin,
  });

  const wallet = admin ? resellers.data?.find((r) => r.id === resellerId) : account.data;
  const paid = !admin || !!resellerId; // a reseller batch is paid from the wallet
  type Option = { id: string; name: string; days: number; unit?: number };
  const options: Option[] = useMemo(
    () =>
      paid
        ? (offered.data ?? []).filter((p) => p.plan_status === "active").map((p) => ({ id: p.plan_id, name: p.plan_name, days: p.duration_days, unit: p.wholesale_minor }))
        : (adminPlans.data ?? []).filter((p) => p.status === "active").map((p) => ({ id: p.id, name: p.name, days: p.duration_days })),
    [paid, offered.data, adminPlans.data],
  );
  const plan = options.find((p) => p.id === planId) ?? options[0];
  const n = Math.max(0, Math.floor(Number(count) || 0));
  const cost = plan?.unit !== undefined ? plan.unit * n : undefined;
  const before = wallet?.balance_minor;
  const after = cost !== undefined && before !== undefined ? before - cost : undefined;
  const currency = wallet?.currency ?? "BDT";
  const short = after !== undefined && after < 0;

  // An order that is paid carries a reference: if its answer is lost, the next
  // click asks for the same cards instead of buying others. The name goes with
  // it, because one made from the time is another a minute later.
  const [orderKey] = useState(() => new RequestKey());
  const named = useRef({ reference: "", name: "" });
  const m = useMutation({
    mutationFn: async () => {
      const own = name.trim();
      const order = { plan_id: plan!.id, count: n };
      if (!paid) return { d: (await unwrap(api.POST("/api/v1/admin/card-batches", { body: { ...order, name: own || autoBatchName(n) } }))).data, repeated: false };
      const { data, repeated } = await orderKey.send({ ...order, own, resellerId }, (header) => {
        const reference = header["Idempotency-Key"];
        if (named.current.reference !== reference) named.current = { reference, name: own || autoBatchName(n) };
        const body = { ...order, name: named.current.name, reference };
        return admin ? api.POST("/api/v1/admin/card-batches", { body: { ...body, reseller_id: resellerId } }) : api.POST("/api/v1/reseller/card-batches", { body });
      });
      return { d: data!.data, repeated };
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: [mode, "cards"] });
      void qc.invalidateQueries({ queryKey: admin ? ["admin", "resellers"] : ["reseller"] });
    },
    onSuccess: async ({ d, repeated }) => {
      // Some of them are used already: which ones is in the batch, not here.
      if (d.numbers.length < d.batch.count) {
        toast(t("errors.already_done"));
        return close();
      }
      const sheet: CardSheet = { cards: d.numbers.map((number, i) => ({ serial: i + 1, number })), batchName: d.batch.name, planName: d.batch.plan_name, planDays: d.batch.plan_duration_days };
      setResult({ sheet, id: d.batch.id, pending: d.batch.status === "pending", selfApproved: d.batch.self_approved, repeated });
      if (!repeated) toast(t("cards.created", { count: d.numbers.length, n: num(d.numbers.length) }));
      setName("");
      // One card is mostly sent as a number, so no file is saved unasked.
      if (sheet.cards.length > 1) await exportAs(format, sheet, d.batch.id);
    },
  });
  async function exportAs(f: ExportFormat, sheet: CardSheet, id: string) {
    setExporting(true);
    try {
      await saveSheet(f, sheet, id);
    } catch {
      toast(t("cards.exportFailed"), "danger");
    } finally {
      setExporting(false);
    }
  }
  const fe = fieldErrors(m.error);
  const single = result?.sheet.cards.length === 1;
  function close() {
    setOpen(false);
    setResult(null);
    m.reset();
    orderKey.closed();
  }

  return (
    <>
      <Button variant="primary" onClick={() => setOpen(true)}>
        <Plus className="size-4" aria-hidden /> {t("cards.generate")}
      </Button>
      {open && !result && (
        <Dialog open onOpenChange={(o) => !o && close()} title={t("cards.generate")}>
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              if (!m.isPending) m.mutate();
            }}
          >
            <Field label={t("cards.quantity")} hint={t("cards.quantityHint")} error={fe.count}>
              {(p) => <Input {...p} type="number" inputMode="numeric" min={1} max={10000} value={count} onChange={(e) => setCount(e.target.value)} required />}
            </Field>
            <Field label={t("overview.plan")} error={fe.plan_id}>
              {(p) => (
                <Select {...p} value={plan?.id ?? ""} onChange={(e) => setPlanId(e.target.value)} required>
                  {options.length === 0 && <option value="">{t("cards.noPlans")}</option>}
                  {options.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name} · {t("cards.days", { count: x.days })}
                      {x.unit !== undefined ? ` · ${money(x.unit, currency)}` : ""}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            {canIssueToReseller && (
              <Field label={t("cards.issueTo")} error={fe.reseller_id}>
                {(p) => (
                  <Select {...p} value={resellerId} onChange={(e) => (setResellerId(e.target.value), setPlanId(""))}>
                    <option value="">{t("cards.staffBatch")}</option>
                    {(resellers.data ?? [])
                      .filter((r) => r.status === "active")
                      .map((r) => (
                        <option key={r.id} value={r.id}>
                          {r.name} · {money(r.balance_minor, r.currency)}
                        </option>
                      ))}
                  </Select>
                )}
              </Field>
            )}
            <Field label={t("cards.batchName")} hint={t("cards.batchNameHint")} error={fe.name}>
              {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={100} placeholder={autoBatchName(n)} />}
            </Field>
            {n !== 1 && (
              <Field label={t("cards.format")}>
                {(p) => (
                  <Select {...p} value={format} onChange={(e) => setFormat(e.target.value as ExportFormat)}>
                    <option value="pdf">{t("cards.pdf")}</option>
                    <option value="csv">{t("cards.csv")}</option>
                  </Select>
                )}
              </Field>
            )}
            {paid && (
              <DefList
                items={[
                  [t("cards.cost"), cost !== undefined ? money(cost, currency) : "—"],
                  short && before !== undefined
                    ? [t("cards.balanceNow"), <span key="b" className="font-semibold text-danger">{money(before, currency)}</span>]
                    : [t("cards.balanceAfter"), after !== undefined ? <span className="font-semibold">{money(after, currency)}</span> : "—"],
                ]}
              />
            )}
            {short && <p className="text-[12.5px] text-danger">{t("cards.notEnough")}</p>}
            {!Object.keys(fe).length && <ErrorNote error={m.error} />}
            <Button type="submit" variant="primary" className="h-11" busy={m.isPending || exporting} disabled={!plan || n < 1 || n > 10000 || short}>
              {t("cards.createN", { count: n, n: num(n) })}
            </Button>
          </form>
        </Dialog>
      )}
      {result && (
        <Dialog open onOpenChange={(o) => !o && close()} title={t("cards.readyTitle", { count: result.sheet.cards.length, n: num(result.sheet.cards.length) })} wide={!single}>
          {single ? (
            <SingleCard sheet={result.sheet} />
          ) : (
            <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("cards.onceOnly")}</p>
          )}
          {result.repeated && <p className="mt-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">{t("errors.already_done")}</p>}
          {result.pending && <p className="mt-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">{t("cards.pendingNote")}</p>}
          {result.selfApproved && !single && <p className="mt-2 rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm">{t("cards.selfApprovedNote")}</p>}
          {!single && (
            <ol className="mt-3 grid max-h-64 grid-cols-2 gap-y-1 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[13px] sm:grid-cols-3">
              {result.sheet.cards.slice(0, 300).map((c) => (
                <li key={c.number}>
                  <span className="text-muted">{serialText(c.serial)}</span> {c.number}
                </li>
              ))}
              {result.sheet.cards.length > 300 && <li className="col-span-full text-muted">{t("cards.more", { n: num(result.sheet.cards.length - 300) })}</li>}
            </ol>
          )}
          <div className="mt-3 flex flex-wrap gap-2">
            <Button variant={single ? "secondary" : "primary"} busy={exporting} onClick={() => void exportAs("pdf", result.sheet, result.id)}>
              <Download className="size-4" aria-hidden /> {t("cards.downloadPdf")}
            </Button>
            {!single && (
              <Button onClick={() => void exportAs("csv", result.sheet, result.id)}>
                <Download className="size-4" aria-hidden /> {t("cards.downloadCsv")}
              </Button>
            )}
          </div>
          <DialogActions>
            <Button onClick={close}>{single ? t("common.close") : t("cards.saved")}</Button>
          </DialogActions>
        </Dialog>
      )}
    </>
  );
}
