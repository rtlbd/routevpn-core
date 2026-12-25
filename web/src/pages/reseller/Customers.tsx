import { getRouteApi, useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useCursorPages } from "@/lib/paging";
import { CUSTOMER_Q_MAX, customersQuery, useDebouncedParam, validateCustomersSearch } from "@/lib/search";
import { keptRequestKey } from "@/lib/wallet";
import { Button, PageHeader } from "@/ui";
import { CreateUser } from "../people/CreateUser";
import { CustomerTable, type ListedCustomer } from "../people/CustomerTable";
import { useBusiness } from "./data";
import { Sell } from "./Sell";

const route = getRouteApi("/authed/reseller/customers");

export default function Customers() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const search = route.useSearch();
  const setSearch = route.useNavigate();
  const update = (patch: Record<string, unknown>) => void setSearch({ search: (prev) => validateCustomersSearch({ ...prev, ...patch }), replace: true });
  const [text, setText] = useDebouncedParam(search.q ?? "", (v) => update({ q: v }), CUSTOMER_Q_MAX);
  const [creating, setCreating] = useState(false);
  const [selling, setSelling] = useState<ListedCustomer | null>(null);
  const business = useBusiness();
  const query = customersQuery(search);
  const list = useCursorPages(["reseller", "customers", query], (cursor) =>
    unwrap(api.GET("/api/v1/reseller/customers", { params: { query: { ...query, cursor, limit: 50 } } })),
  );
  // Neither closing the dialog nor leaving the page loses the key of a sale whose outcome is unknown.
  const requestKey = selling && keptRequestKey(`sale:${selling.user_id}`);
  // A late answer closes only its own customer's dialog, not one opened since.
  const close = (id: string) => setSelling((now) => (now?.user_id === id ? null : now));
  return (
    <>
      <PageHeader
        inline
        title={t("nav.customers")}
        actions={
          <Button variant="primary" onClick={() => setCreating(true)}>
            {t("people.createCustomer")}
          </Button>
        }
      />
      <CustomerTable
        list={list}
        counts={business.data?.customers}
        search={search}
        text={text}
        onText={setText}
        onTerm={(term) => update({ term })}
        onOpen={(c) => void navigate({ to: "/reseller/customers/$userId", params: { userId: c.user_id } })}
        action={(c) =>
          c.status === "active" && (
            <Button size="sm" className="w-28" onClick={() => setSelling(c)}>
              {c.subscription ? t("reseller.extend") : t("reseller.sell")}
            </Button>
          )
        }
        noneYet={t("reseller.noCustomersBody")}
      />
      <CreateUser mode="reseller" open={creating} onClose={() => setCreating(false)} />
      {selling && requestKey && (
        <Sell key={selling.user_id} customer={selling} currentPlanId={selling.subscription?.plan_id} requestKey={requestKey} onClose={() => (requestKey.closed(), close(selling.user_id))} />
      )}
    </>
  );
}
