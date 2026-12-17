import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { api, ApiError, idem, unwrap, type Schemas } from "@/api/client";
import { useAuth } from "@/auth/session";
import { DAILY_LIMIT_MS, DEFAULT_REGION, ENDPOINT_EXAMPLE, PROVIDERS, regionFor, WAL_LIMIT_MS, type Operation, type Provider } from "@/lib/backups";
import { Badge, Button, Checkbox, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, Panel, Select, useToast } from "@/ui";
import { ActionButton } from "../common";
import { KEY, When, type Destination } from "./shared";

export const MAX_DESTINATIONS = 8;

/** The off-host buckets the runner copies the encrypted backups to. */
export function Destinations({
  destinations,
  online,
  busy,
  onStarted,
}: {
  destinations: Destination[];
  /** The runner is online: operations can be started. */
  online: boolean;
  /** A restore is running: nothing else can be done. */
  busy: boolean;
  onStarted: (op: Operation) => void;
}) {
  const { t } = useTranslation();
  const { can } = useAuth();
  const toast = useToast();
  const manage = can("backups:manage");
  const [editing, setEditing] = useState<Destination | "new" | null>(null);
  const start = useMutation({
    mutationFn: (v: { kind: "destination_test" | "destination_list"; id: string }) =>
      unwrap(api.POST("/api/v1/admin/backups/operations", { params: { header: idem() }, body: { kind: v.kind, destination_id: v.id } })).then((r) => r.data),
    onSuccess: (op) => {
      toast(t("backups.queued"));
      onStarted(op);
    },
  });
  const full = destinations.length >= MAX_DESTINATIONS;
  const canRun = manage && online && !busy;
  const actions = (d: Destination) =>
    manage && (
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={!canRun || !d.enabled} busy={start.isPending && start.variables?.id === d.id && start.variables.kind === "destination_test"}
          onClick={() => start.mutate({ kind: "destination_test", id: d.id })}>
          {t("backups.dest.test")}
        </Button>
        <Button size="sm" disabled={!canRun || !d.enabled} busy={start.isPending && start.variables?.id === d.id && start.variables.kind === "destination_list"}
          onClick={() => start.mutate({ kind: "destination_list", id: d.id })}>
          {t("backups.dest.list")}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => setEditing(d)} disabled={busy}>{t("common.edit")}</Button>
        <ActionButton
          size="sm"
          variant="danger"
          label={t("backups.dest.delete")}
          title={t("backups.dest.deleteTitle", { name: d.name })}
          body={t("backups.dest.deleteBody")}
          action={() => unwrap(api.DELETE("/api/v1/admin/backups/destinations/{destinationID}", { params: { path: { destinationID: d.id } } }))}
          invalidate={[[...KEY]]}
          done={t("backups.dest.deleted")}
        />
      </div>
    );
  const provider = (p: Provider) => t(`backups.provider.${p}`);
  return (
    <Panel
      title={t("backups.dest.title")}
      flush
      className="mt-5"
      actions={manage && (
        <Button size="sm" variant="primary" disabled={full || busy} onClick={() => setEditing("new")}>{t("backups.dest.add")}</Button>
      )}
    >
      {full && manage && <p className="border-b border-line px-4 py-2.5 text-[13px] text-muted">{t("backups.dest.max", { n: MAX_DESTINATIONS })}</p>}
      {start.error && <div className="border-b border-line p-4"><ErrorNote error={start.error} reason /></div>}
      <DataTable
        rows={destinations}
        rowKey={(d) => d.id}
        columns={[
          {
            key: "n",
            header: t("backups.dest.name"),
            primary: true,
            cell: (d) => (
              <span className="flex flex-col">
                <span className="font-medium">{d.name}</span>
                <span className="text-[12.5px] text-muted">{provider(d.provider)}</span>
              </span>
            ),
          },
          { key: "b", header: t("backups.dest.bucket"), cell: (d) => <span className="font-mono text-[12.5px] break-all">{d.bucket}/{d.prefix}</span> },
          { key: "e", header: t("backups.dest.endpoint"), desktopOnly: true, cell: (d) => <span className="font-mono text-[12.5px] break-all">{d.endpoint}</span> },
          { key: "s", header: t("common.status"), cell: (d) => (d.enabled ? <Badge tone="ok">{t("status.enabled")}</Badge> : <Badge>{t("status.disabled")}</Badge>) },
          { key: "c", header: t("backups.dest.lastCopy"), cell: (d) => <When iso={d.last_copy_at} limit={d.enabled ? DAILY_LIMIT_MS : undefined} /> },
          { key: "w", header: t("backups.dest.lastWal"), cell: (d) => <When iso={d.last_wal_copy_at} limit={d.enabled ? WAL_LIMIT_MS : undefined} /> },
          { key: "x", header: <span className="sr-only">{t("common.actions")}</span>, desktopOnly: true, cell: (d) => actions(d) },
        ]}
        card={(d) => (
          <div className="flex flex-col gap-2">
            <div className="flex items-start justify-between gap-2">
              <span className="flex min-w-0 flex-col">
                <span className="font-medium">{d.name}</span>
                <span className="text-[12.5px] text-muted">{provider(d.provider)}</span>
              </span>
              {d.enabled ? <Badge tone="ok">{t("status.enabled")}</Badge> : <Badge>{t("status.disabled")}</Badge>}
            </div>
            <span className="font-mono text-[12.5px] break-all text-ink-2">{d.endpoint} · {d.bucket}/{d.prefix}</span>
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13.5px]">
              <dt className="text-muted">{t("backups.dest.lastCopy")}</dt>
              <dd className="min-w-0"><When iso={d.last_copy_at} limit={d.enabled ? DAILY_LIMIT_MS : undefined} /></dd>
              <dt className="text-muted">{t("backups.dest.lastWal")}</dt>
              <dd className="min-w-0"><When iso={d.last_wal_copy_at} limit={d.enabled ? WAL_LIMIT_MS : undefined} /></dd>
            </dl>
            {actions(d)}
          </div>
        )}
        empty={
          <Empty
            title={t("backups.dest.none")}
            action={manage && <Button variant="primary" onClick={() => setEditing("new")} disabled={busy}>{t("backups.dest.add")}</Button>}
          >
            {t("backups.dest.noneBody")}
          </Empty>
        }
      />
      {manage && !online && destinations.length > 0 && <p className="border-t border-line px-4 py-2.5 text-[13px] text-muted">{t("backups.needsRunner")}</p>}
      {editing && <DestinationDialog destination={editing === "new" ? null : editing} onClose={() => setEditing(null)} />}
    </Panel>
  );
}

const NAME = /^[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}$/;
const ENDPOINT = /^https?:\/\/[^/\s?#]+\/?$/;
const BUCKET = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;
const REGION = /^[a-z0-9-]{0,32}$/;
const ACCESS_KEY = /^[A-Za-z0-9+/=_.-]{1,128}$/;
const SECRET = /^[A-Za-z0-9+/=_.~-]{8,128}$/;

// Messages are translation keys.
const schema = (creating: boolean) =>
  z
    .object({
      name: z.string().regex(NAME, "backups.dest.v.name"),
      provider: z.enum(["cloudflare_r2", "garage", "s3"]),
      endpoint: z.string().max(300, "backups.dest.v.endpoint").regex(ENDPOINT, "backups.dest.v.endpoint"),
      bucket: z.string().regex(BUCKET, "backups.dest.v.bucket"),
      prefix: z.string().max(200, "backups.dest.v.prefix"),
      region: z.string().regex(REGION, "backups.dest.v.region"),
      access_key_id: z.string().regex(ACCESS_KEY, "backups.dest.v.accessKey"),
      secret_access_key: z.string(),
      enabled: z.boolean(),
    })
    .superRefine((v, ctx) => {
      if (v.provider === "cloudflare_r2" && v.endpoint.startsWith("http://")) ctx.addIssue({ code: "custom", path: ["endpoint"], message: "backups.dest.v.https" });
      if (creating && v.secret_access_key === "") ctx.addIssue({ code: "custom", path: ["secret_access_key"], message: "backups.dest.v.secretRequired" });
      else if (v.secret_access_key !== "" && !SECRET.test(v.secret_access_key)) ctx.addIssue({ code: "custom", path: ["secret_access_key"], message: "backups.dest.v.secret" });
    });
type Form = z.infer<ReturnType<typeof schema>>;
type Body = Schemas["BackupDestinationInput"];

/**
 * Add or change a destination. The secret key is write-only: it is never
 * shown, and an edit keeps the stored one unless a new one is typed.
 */
function DestinationDialog({ destination, onClose }: { destination: Destination | null; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const creating = destination === null;
  const form = useForm<Form>({
    resolver: zodResolver(schema(creating)),
    defaultValues: destination
      ? {
          name: destination.name,
          provider: destination.provider,
          endpoint: destination.endpoint,
          bucket: destination.bucket,
          prefix: destination.prefix,
          region: destination.region,
          access_key_id: destination.access_key_id,
          secret_access_key: "",
          enabled: destination.enabled,
        }
      : { name: "", provider: "garage", endpoint: "", bucket: "", prefix: "routevpn", region: DEFAULT_REGION.garage, access_key_id: "", secret_access_key: "", enabled: true },
  });
  const save = useMutation({
    // No variables: the secret key stays out of the mutation cache.
    mutationFn: () => {
      const v = form.getValues();
      const body: Body = {
        name: v.name.trim(),
        provider: v.provider,
        endpoint: v.endpoint.trim().replace(/\/$/, ""),
        bucket: v.bucket.trim(),
        prefix: v.prefix.trim(),
        region: v.region.trim(),
        access_key_id: v.access_key_id.trim(),
        enabled: v.enabled,
        ...(v.secret_access_key ? { secret_access_key: v.secret_access_key } : {}),
      };
      return destination
        ? unwrap(api.PUT("/api/v1/admin/backups/destinations/{destinationID}", { params: { path: { destinationID: destination.id } }, body: { ...body, base_version: destination.version } }))
        : unwrap(api.POST("/api/v1/admin/backups/destinations", { params: { header: idem() }, body }));
    },
    gcTime: 0,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: KEY });
      toast(creating ? t("backups.dest.added") : t("common.saved"));
      form.reset();
      onClose();
    },
    onError: (err) => {
      // Changed meanwhile: the next open starts from the latest values.
      if (err instanceof ApiError && err.status === 409) void qc.invalidateQueries({ queryKey: KEY });
    },
  });
  const api422 = fieldErrors(save.error);
  const { errors } = form.formState;
  const err = (k: keyof Form) => {
    const m = errors[k]?.message;
    return m ? t(m) : api422[k];
  };
  const provider = form.watch("provider");
  const reg = form.register;
  const stale = save.error instanceof ApiError && save.error.status === 409 && !creating;
  const close = () => {
    form.reset();
    onClose();
  };
  return (
    <Dialog open onOpenChange={(o) => !o && close()} title={creating ? t("backups.dest.add") : t("backups.dest.editTitle", { name: destination.name })} wide>
      <form className="flex flex-col gap-4" noValidate onSubmit={form.handleSubmit(() => save.mutate())}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t("backups.dest.name")} error={err("name")} hint={t("backups.dest.nameHint")}>
            {(p) => <Input {...p} {...reg("name")} maxLength={40} autoComplete="off" placeholder="RouteS3" />}
          </Field>
          <Field label={t("backups.dest.provider")} error={err("provider")}>
            {(p) => (
              <Select
                {...p}
                {...reg("provider", {
                  onChange: (e: { target: { value: Provider } }) => form.setValue("region", regionFor(e.target.value, form.getValues("region"))),
                })}
              >
                {PROVIDERS.map((x) => <option key={x} value={x}>{t(`backups.provider.${x}`)}</option>)}
              </Select>
            )}
          </Field>
        </div>
        <p className="text-[13px] text-muted">{t(`backups.dest.providerHint.${provider}`)}</p>
        <Field label={t("backups.dest.endpoint")} error={err("endpoint")} hint={t("backups.dest.endpointHint")}>
          {(p) => <Input {...p} {...reg("endpoint")} inputMode="url" autoComplete="off" spellCheck={false} placeholder={ENDPOINT_EXAMPLE[provider]} className="font-mono text-[14px]" />}
        </Field>
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label={t("backups.dest.bucketName")} error={err("bucket")}>
            {(p) => <Input {...p} {...reg("bucket")} autoComplete="off" spellCheck={false} placeholder="routevpn-backups" className="font-mono text-[14px]" />}
          </Field>
          <Field label={t("backups.dest.prefix")} error={err("prefix")} hint={t("backups.dest.prefixHint")}>
            {(p) => <Input {...p} {...reg("prefix")} autoComplete="off" spellCheck={false} placeholder="routevpn" className="font-mono text-[14px]" />}
          </Field>
          <Field label={t("backups.dest.region")} error={err("region")} hint={t("backups.dest.regionHint", { region: DEFAULT_REGION[provider] })}>
            {(p) => <Input {...p} {...reg("region")} autoComplete="off" spellCheck={false} placeholder={DEFAULT_REGION[provider]} className="font-mono text-[14px]" />}
          </Field>
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t("backups.dest.accessKey")} error={err("access_key_id")}>
            {(p) => <Input {...p} {...reg("access_key_id")} autoComplete="off" spellCheck={false} className="font-mono text-[14px]" />}
          </Field>
          <Field label={t("backups.dest.secretKey")} error={err("secret_access_key")} hint={creating ? t("backups.dest.secretHintNew") : t("backups.dest.secretHintKeep")}>
            {(p) => <Input {...p} {...reg("secret_access_key")} type="password" autoComplete="new-password" spellCheck={false} className="font-mono text-[14px]" />}
          </Field>
        </div>
        <Checkbox label={t("backups.dest.enabled")} checked={form.watch("enabled")} onChange={(e) => form.setValue("enabled", e.target.checked, { shouldDirty: true })} />
        {Object.keys(api422).length === 0 && <ErrorNote error={save.error} reason />}
        {stale && <p className="text-[13px] text-muted">{t("backups.dest.stale")}</p>}
        <DialogActions>
          <Button onClick={close}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={save.isPending}>
            {creating ? t("backups.dest.add") : t("common.save")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
