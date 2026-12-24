import { useMutation, useQuery, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { plainIP, usedPercent, type APIKey } from "@/lib/apikeys";
import { dateTime, money, num, relative } from "@/lib/format";
import { Badge, Button, DataTable, DefList, Dialog, DialogActions, Empty, ErrorNote, useToast } from "@/ui";

/*
 * The list and details of a reseller's API keys (ADR-0052), for the
 * reseller and for staff. `resellerId` is set on the staff page only: it
 * chooses which endpoints are used.
 */

function useMay() {
  const { t } = useTranslation();
  return (k: APIKey) => [t("apiKeys.scope.read"), ...k.scopes.map((s) => t(`apiKeys.scope.${s}`))].join(" · ");
}

function KeyStatus({ k }: { k: APIKey }) {
  const { t } = useTranslation();
  return <Badge tone={k.revoked_at ? "neutral" : "ok"}>{k.revoked_at ? t("apiKeys.off") : t("apiKeys.on")}</Badge>;
}

function Spend({ k, currency }: { k: APIKey; currency: string }) {
  const { t } = useTranslation();
  if (k.daily_limit_minor == null) return <span className="text-muted">{t("apiKeys.readsOnly")}</span>;
  return (
    <span className="flex w-full min-w-36 flex-col gap-1.5">
      <span className="num">
        {money(k.spent_24h_minor, currency)} <span className="text-muted">/ {money(k.daily_limit_minor, currency)}</span>
      </span>
      <span className="h-1.5 w-full rounded-full bg-surface-2" aria-hidden>
        <span className="block h-full rounded-full bg-ink-2" style={{ width: `${usedPercent(k.spent_24h_minor, k.daily_limit_minor)}%` }} />
      </span>
    </span>
  );
}

function LastUsed({ k }: { k: APIKey }) {
  const { t } = useTranslation();
  if (!k.last_used_at) return <span className="text-muted">{t("apiKeys.neverUsed")}</span>;
  return <span title={dateTime(k.last_used_at)}>{relative(k.last_used_at)}</span>;
}

export function Keys({ data, resellerId, queryKey, canRevoke, emptyAction }: { data: Schemas["ResellerAPI"]; resellerId?: string; queryKey: QueryKey; canRevoke: boolean; emptyAction?: React.ReactNode }) {
  const { t } = useTranslation();
  const may = useMay();
  const [open, setOpen] = useState<string | null>(null);
  const [revoke, setRevoke] = useState<APIKey | null>(null);
  const cur = data.currency;
  // Looked up in the list, so the window shows what the last load says.
  const shown = data.keys.find((k) => k.id === open);
  return (
    <>
      <DataTable
        rows={data.keys}
        rowKey={(k) => k.id}
        onRowClick={(k) => setOpen(k.id)}
        card={(k) => (
          <span className="flex w-full flex-col gap-2 text-left">
            <span className="flex items-start justify-between gap-3">
              <span className="flex min-w-0 flex-col">
                <span className="truncate font-medium">{k.name}</span>
                <span className="text-[12.5px] text-muted">{may(k)}</span>
              </span>
              <KeyStatus k={k} />
            </span>
            <span className="text-sm"><Spend k={k} currency={cur} /></span>
          </span>
        )}
        columns={[
          {
            key: "n",
            header: t("apiKeys.key"),
            primary: true,
            cell: (k) => (
              <span className="flex flex-col">
                <span className="font-medium">{k.name}</span>
                <span className="font-mono text-[12.5px] text-muted">rvk_…{k.hint}</span>
              </span>
            ),
          },
          { key: "p", header: t("apiKeys.can"), cell: may },
          { key: "s", header: t("apiKeys.spentOfLimit"), cell: (k) => <Spend k={k} currency={cur} /> },
          { key: "u", header: t("apiKeys.lastUsed"), cell: (k) => <LastUsed k={k} /> },
          { key: "st", header: t("common.status"), cell: (k) => <KeyStatus k={k} /> },
        ]}
        empty={<Empty title={t("apiKeys.none")} action={emptyAction}>{resellerId ? undefined : t("apiKeys.noneBody")}</Empty>}
      />
      {shown && (
        <KeyDetail k={shown} currency={cur} resellerId={resellerId} onClose={() => setOpen(null)} onRevoke={canRevoke && !shown.revoked_at ? () => (setRevoke(shown), setOpen(null)) : undefined} />
      )}
      {revoke && <Revoke k={revoke} resellerId={resellerId} queryKey={queryKey} onClose={() => setRevoke(null)} />}
    </>
  );
}

const PURCHASES = 5;

function KeyDetail({ k, currency, resellerId, onClose, onRevoke }: { k: APIKey; currency: string; resellerId?: string; onClose: () => void; onRevoke?: () => void }) {
  const { t } = useTranslation();
  const may = useMay();
  const query = { api_key_id: k.id, limit: PURCHASES };
  const bought = useQuery({
    queryKey: resellerId ? ["admin", "reseller", resellerId, "ledger", "key", k.id] : ["reseller", "ledger", "key", k.id],
    queryFn: () =>
      (resellerId
        ? unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/transactions", { params: { path: { resellerID: resellerId }, query } }))
        : unwrap(api.GET("/api/v1/reseller/transactions", { params: { query } }))
      ).then((r) => r.data),
    enabled: k.scopes.length > 0,
  });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={k.name}>
      <div className="mb-3 flex items-center justify-between">
        <span className="font-mono text-sm">rvk_…{k.hint}</span>
        <KeyStatus k={k} />
      </div>
      <DefList
        items={[
          [t("apiKeys.can"), may(k)],
          [t("apiKeys.spent24h"), <Spend k={k} currency={currency} />],
          [
            t("apiKeys.lastUsed"),
            <>
              <LastUsed k={k} />
              {k.last_used_ip && <span className="num"> · {k.last_used_ip}</span>}
            </>,
          ],
          [t("apiKeys.fromIP"), k.allowed_ips.length ? <span className="num">{k.allowed_ips.map(plainIP).join(", ")}</span> : t("apiKeys.anyIP")],
          [t("apiKeys.made"), dateTime(k.created_at)],
          ...(k.revoked_at ? [[t("apiKeys.turnedOff"), dateTime(k.revoked_at)] as [string, string]] : []),
        ]}
      />
      {k.scopes.length > 0 && (
        <>
          <h3 className="mb-1 mt-5 text-[13px] font-semibold text-ink-2">{t("apiKeys.lastPurchases")}</h3>
          {bought.isLoading && <p className="py-2 text-sm text-muted" role="status">{t("common.loading")}</p>}
          <ErrorNote error={bought.error} />
          {bought.data?.length === 0 && <p className="py-2 text-sm text-muted">{t("apiKeys.noPurchases")}</p>}
          {!!bought.data?.length && (
            <ul className="divide-y divide-line border-y border-line text-sm">
              {bought.data.map((x) => (
                <li key={x.id} className="flex items-center justify-between gap-3 py-2">
                  <span className="flex min-w-0 flex-col">
                    <span>{x.kind === "card_batch" ? t("apiKeys.boughtCards", { count: x.quantity ?? 0, n: num(x.quantity ?? 0) }) : t(`reseller.kind.${x.kind}`)}</span>
                    <span className="text-[12.5px] text-muted">{dateTime(x.created_at)}</span>
                  </span>
                  <span className="num">{money(-x.amount_minor, x.currency)}</span>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
      {/* No "Close" beside it: in Bangla both would read "turn off". */}
      {onRevoke && <DialogActions><Button variant="danger" onClick={onRevoke}>{t("apiKeys.turnOff")}</Button></DialogActions>}
    </Dialog>
  );
}

function Revoke({ k, resellerId, queryKey, onClose }: { k: APIKey; resellerId?: string; queryKey: QueryKey; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const m = useMutation({
    mutationFn: () =>
      resellerId
        ? unwrap(api.POST("/api/v1/admin/resellers/{resellerID}/api-keys/{keyID}/revoke", { params: { path: { resellerID: resellerId, keyID: k.id } } }))
        : unwrap(api.POST("/api/v1/reseller/api-keys/{keyID}/revoke", { params: { path: { keyID: k.id } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey });
      toast(t("apiKeys.turnedOffToast"));
      onClose();
    },
  });
  return (
    <Dialog open onOpenChange={(o) => !o && !m.isPending && onClose()} title={t("apiKeys.turnOffTitle", { name: k.name })}>
      <p className="text-sm">{t("apiKeys.turnOffBody")}</p>
      <ErrorNote error={m.error} className="mt-3" />
      <DialogActions>
        <Button onClick={onClose} disabled={m.isPending}>{t("common.cancel")}</Button>
        <Button variant="danger" busy={m.isPending} onClick={() => m.mutate()}>{t("apiKeys.turnOff")}</Button>
      </DialogActions>
    </Dialog>
  );
}
