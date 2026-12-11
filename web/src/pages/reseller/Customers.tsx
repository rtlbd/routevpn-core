import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap } from "@/api/client";
import { date } from "@/lib/format";
import { Button, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, useToast } from "@/ui";
import { Status } from "../status";
import { useCustomers } from "./data";

export default function Customers() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const list = useCustomers();
  const [q, setQ] = useState("");
  const [inviting, setInviting] = useState(false);
  const rows = list.data?.filter((c) => c.email.toLowerCase().includes(q.trim().toLowerCase()));
  return (
    <>
      <PageHeader
        title={t("nav.customers")}
        description={t("reseller.customersLead")}
        actions={
          <Button variant="primary" onClick={() => setInviting(true)}>
            {t("reseller.invite")}
          </Button>
        }
      />
      <Panel
        flush
        actions={
          <Input
            type="search"
            placeholder={t("common.search")}
            aria-label={t("common.search")}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            className="h-9 w-full sm:w-64"
          />
        }
      >
        <DataTable
          rows={rows}
          loading={list.isLoading}
          error={list.error}
          onRetry={() => void list.refetch()}
          rowKey={(c) => c.user_id}
          onRowClick={(c) => void navigate({ to: "/reseller/customers/$userId", params: { userId: c.user_id } })}
          columns={[
            { key: "email", header: t("auth.email"), primary: true, cell: (c) => <span className="font-medium">{c.email}</span> },
            { key: "status", header: t("reseller.account"), cell: (c) => <Status value={c.status} /> },
            { key: "since", header: t("reseller.since"), cell: (c) => date(c.created_at) },
          ]}
          empty={<Empty title={t("reseller.noCustomers")}>{t("reseller.noCustomersBody")}</Empty>}
        />
      </Panel>
      <Invite open={inviting} onClose={() => setInviting(false)} />
    </>
  );
}

function Invite({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [email, setEmail] = useState("");
  const m = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/reseller/customers", { params: { header: idem() }, body: { email: email.trim() } })),
    onSuccess: () => {
      toast(t("reseller.invited", { email }));
      setEmail("");
      void qc.invalidateQueries({ queryKey: ["reseller", "customers"] });
      onClose();
    },
  });
  const fe = fieldErrors(m.error);
  return (
    <Dialog open={open} onOpenChange={(o) => !o && (onClose(), m.reset())} title={t("reseller.inviteTitle")} description={t("reseller.inviteLead")}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("auth.email")} error={fe.email}>
          {(p) => <Input {...p} type="email" value={email} onChange={(e) => setEmail(e.target.value)} required autoFocus />}
        </Field>
        {!fe.email && <ErrorNote error={m.error} className="mt-3" />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending}>
            {t("reseller.sendInvite")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
