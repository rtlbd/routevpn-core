import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { date, money } from "@/lib/format";
import { Button, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel } from "@/ui";
import { Status } from "../status";

export default function Resellers() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const list = useQuery({ queryKey: ["admin", "resellers"], queryFn: () => unwrap(api.GET("/api/v1/admin/resellers", { params: { query: { limit: 200 } } })).then((r) => r.data) });
  return (
    <>
      <PageHeader title={t("nav.resellers")} description={t("adminRes.lead")} actions={can("resellers:write") && <Button variant="primary" onClick={() => setCreating(true)}>{t("adminRes.add")}</Button>} />
      <Panel flush>
        <DataTable
          rows={list.data}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(r) => r.id}
          onRowClick={(r) => void navigate({ to: "/admin/resellers/$resellerId", params: { resellerId: r.id } })}
          columns={[
            { key: "n", header: t("roles.name"), primary: true, cell: (r) => <span className="font-medium">{r.name}</span> },
            { key: "b", header: t("reseller.balance"), numeric: true, cell: (r) => <span className={r.balance_minor <= 0 ? "text-warn" : ""}>{money(r.balance_minor, r.currency)}</span> },
            { key: "s", header: t("common.status"), cell: (r) => <Status value={r.status} /> },
            { key: "c", header: t("adminRes.since"), desktopOnly: true, cell: (r) => date(r.created_at) },
          ]}
          empty={<Empty title={t("adminRes.none")}>{t("adminRes.noneBody")}</Empty>}
        />
      </Panel>
      {creating && <CreateReseller onClose={() => setCreating(false)} onCreated={(id) => void navigate({ to: "/admin/resellers/$resellerId", params: { resellerId: id } })} />}
    </>
  );
}

function CreateReseller({ onClose, onCreated }: { onClose: () => void; onCreated: (id: string) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [currency, setCurrency] = useState("BDT");
  const m = useMutation({
    mutationFn: async () => {
      const users = await unwrap(api.GET("/api/v1/admin/users", { params: { query: { email_prefix: email.trim().toLowerCase(), limit: 2 } } })).then((r) => r.data);
      const u = users.find((x) => x.email.toLowerCase() === email.trim().toLowerCase());
      if (!u) throw new Error(t("adminRes.noUser"));
      return unwrap(api.POST("/api/v1/admin/resellers", { params: { header: idem() }, body: { user_id: u.id, name: name.trim(), currency: currency.trim().toUpperCase() } })).then((r) => r.data);
    },
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: ["admin", "resellers"] });
      onClose();
      onCreated(r.id);
    },
  });
  const fe = fieldErrors(m.error);
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("adminRes.add")}>
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); m.mutate(); }}>
        <p className="text-sm text-ink-2">{t("adminRes.addLead")}</p>
        <Field label={t("auth.email")} error={fe.user_id}>{(p) => <Input {...p} type="email" value={email} onChange={(e) => setEmail(e.target.value)} required />}</Field>
        <Field label={t("adminRes.shopName")} error={fe.name}>{(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />}</Field>
        <Field label={t("adminPlans.currency")} hint={t("adminRes.currencyHint")} error={fe.currency}>{(p) => <Input {...p} value={currency} onChange={(e) => setCurrency(e.target.value)} required maxLength={3} className="w-28 font-mono uppercase" />}</Field>
        {!Object.keys(fe).length && <ErrorNote error={m.error} />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending}>{t("adminRes.add")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
