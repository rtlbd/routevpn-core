import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { Keys } from "@/pages/apikeys/keys";
import { money, toMajor, toMinor } from "@/lib/format";
import { Badge, Button, Checkbox, Dialog, DialogActions, ErrorNote, Field, Input, Panel, Textarea, cx, fieldErrors, useToast } from "@/ui";

/** A reseller's use of the API (ADR-0052): the switch, the 24-hour limit and the keys. */
export function ApiPanel({ reseller }: { reseller: Schemas["Reseller"] }) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const [edit, setEdit] = useState(false);
  const write = can("resellers:write");
  const queryKey = ["admin", "reseller", reseller.id, "api"];
  const q = useQuery({
    queryKey,
    queryFn: () => unwrap(api.GET("/api/v1/admin/resellers/{resellerID}/api", { params: { path: { resellerID: reseller.id } } })).then((r) => r.data),
  });
  const d = q.data;
  const list = !!d && (d.enabled || d.keys.length > 0);
  return (
    <Panel
      title={t("nav.api")}
      flush
      className="mt-5"
      actions={d && write && <Button size="sm" variant={d.enabled ? "secondary" : "primary"} onClick={() => setEdit(true)}>{d.enabled ? t("adminApi.change") : t("adminApi.turnOn")}</Button>}
    >
      {q.isLoading && <p className="px-4 py-3 text-sm text-muted" role="status">{t("common.loading")}</p>}
      {q.error && <ErrorNote error={q.error} className="m-4" />}
      {d && (
        <div className={cx("flex flex-wrap items-center gap-x-6 gap-y-2 px-4 py-3 text-sm", list && "border-b border-line")}>
          <Badge tone={d.enabled ? "ok" : "neutral"}>{d.enabled ? t("apiKeys.on") : t("apiKeys.off")}</Badge>
          {d.enabled && d.daily_limit_minor != null ? (
            <span>
              {t("adminApi.spent")} <span className="num font-medium">{money(d.spent_24h_minor, d.currency)}</span>{" "}
              <span className="num text-muted">/ {money(d.daily_limit_minor, d.currency)}</span>
            </span>
          ) : (
            <span className="text-muted">{t("adminApi.offNote")}</span>
          )}
        </div>
      )}
      {list && <Keys data={d} resellerId={reseller.id} queryKey={queryKey} canRevoke={write} />}
      {edit && d && <Settings reseller={reseller} data={d} queryKey={queryKey} onClose={() => setEdit(false)} />}
    </Panel>
  );
}

function Settings({ reseller, data, queryKey, onClose }: { reseller: Schemas["Reseller"]; data: Schemas["ResellerAPI"]; queryKey: string[]; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const cur = data.currency;
  const [on, setOn] = useState(true);
  const [limit, setLimit] = useState(data.daily_limit_minor != null ? toMajor(data.daily_limit_minor, cur) : "");
  const [reason, setReason] = useState("");
  const m = useMutation({
    mutationFn: () =>
      unwrap(
        api.PUT("/api/v1/admin/resellers/{resellerID}/api", {
          params: { path: { resellerID: reseller.id } },
          body: { enabled: on, reason: reason.trim(), ...(on ? { daily_limit_minor: toMinor(limit, cur) } : {}) },
        }),
      ),
    onSuccess: (r) => {
      qc.setQueryData(queryKey, r.data);
      toast(t("common.saved"));
      onClose();
    },
  });
  const fe = fieldErrors(m.error);
  return (
    <Dialog open onOpenChange={(o) => !o && !m.isPending && onClose()} title={t("adminApi.title", { name: reseller.name })}>
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); m.mutate(); }}>
        {data.enabled && <Checkbox checked={on} onChange={(e) => setOn(e.target.checked)} label={<span className="font-medium">{t("adminApi.allowed")}</span>} />}
        {on ? (
          <Field label={t("apiKeys.limit", { cur })} hint={t("adminApi.limitHint")} error={fe.daily_limit_minor}>
            {(p) => <Input {...p} type="number" inputMode="decimal" min={toMajor(1, cur)} step="any" value={limit} onChange={(e) => setLimit(e.target.value)} required />}
          </Field>
        ) : (
          <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("adminApi.offWarning")}</p>
        )}
        <Field label={t("admin.reason")} hint={t("admin.reasonHint")} error={fe.reason}>
          {(p) => <Textarea {...p} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} rows={2} required />}
        </Field>
        {!fe.daily_limit_minor && !fe.reason && <ErrorNote error={m.error} reason />}
        <DialogActions>
          <Button onClick={onClose} disabled={m.isPending}>{t("common.cancel")}</Button>
          <Button type="submit" variant={on ? "primary" : "danger"} busy={m.isPending}>{on ? (data.enabled ? t("common.save") : t("adminApi.turnOn")) : t("adminApi.turnOff")}</Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
