import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { date } from "@/lib/format";
import { Button, DataTable, Empty, Input, PageHeader, Panel } from "@/ui";
import { CreateUser } from "../people/CreateUser";
import { Status } from "../status";
import { useCustomers } from "./data";

export default function Customers() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const list = useCustomers();
  const [q, setQ] = useState("");
  const [creating, setCreating] = useState(false);
  const rows = list.data?.filter((c) => c.email.toLowerCase().includes(q.trim().toLowerCase()));
  return (
    <>
      <PageHeader
        title={t("nav.customers")}
        description={t("reseller.customersLead")}
        actions={
          <Button variant="primary" onClick={() => setCreating(true)}>
            {t("people.createCustomer")}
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
      <CreateUser mode="reseller" open={creating} onClose={() => setCreating(false)} />
    </>
  );
}
