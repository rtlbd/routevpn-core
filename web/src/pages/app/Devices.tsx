import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { MoreHorizontal } from "lucide-react";
import * as Menu from "@radix-ui/react-dropdown-menu";
import { useSearch } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { dateTime, regionName, relative } from "@/lib/format";
import { Button, Checkbox, DataTable, Dialog, DialogActions, Empty, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, Select, useToast } from "@/ui";
import { ConnectHistory } from "../ConnectHistory";
import { LocationNote, Origin } from "../location";
import { Status } from "../status";
import { ConfigFlow, ShowConfig } from "./ConfigFlow";
import { useCurrent } from "./Overview";

type Device = Schemas["Device"];
const PLATFORMS: Schemas["DevicePlatform"][] = ["android", "ios", "windows", "macos", "linux"];

export default function Devices() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [showRevoked, setShowRevoked] = useState(false);
  const search = useSearch({ strict: false }) as { add?: unknown };
  const [adding, setAdding] = useState(search.add === true || search.add === "true");
  const [config, setConfig] = useState<Device | null>(null);
  const [showing, setShowing] = useState<Device | null>(null);
  const [renaming, setRenaming] = useState<Device | null>(null);
  const [removing, setRemoving] = useState<Device | null>(null);
  const [history, setHistory] = useState<Device | null>(null);
  const sub = useCurrent();
  const devices = useQuery({
    queryKey: ["devices", showRevoked],
    queryFn: () =>
      unwrap(api.GET("/api/v1/devices", { params: { query: showRevoked ? {} : { status: "active" } } })).then((r) => r.data),
  });
  const conns = useQuery({
    queryKey: ["connections"],
    queryFn: () => unwrap(api.GET("/api/v1/vpn/connections")).then((r) => r.data),
  });
  const connOf = (d: Device) => conns.data?.find((c) => c.device_id === d.id && c.status !== "revoked");
  const full = sub.data ? sub.data.devices_used >= sub.data.device_limit : false;
  // The configuration can be shown again while the server holds the key and
  // the device has an active connection.
  const canShow = (d: Device) => d.private_key_stored && connOf(d)?.status === "active";
  const menu = (d: Device, mobile?: boolean) => (
    <RowMenu
      onShow={canShow(d) ? () => setShowing(d) : undefined}
      onConfig={() => setConfig(d)}
      onRename={() => setRenaming(d)}
      onHistory={() => setHistory(d)}
      onRemove={() => setRemoving(d)}
      mobile={mobile}
    />
  );

  const remove = useMutation({
    mutationFn: (d: Device) => unwrap(api.DELETE("/api/v1/devices/{deviceID}", { params: { path: { deviceID: d.id } } })),
    onSuccess: () => {
      setRemoving(null);
      toast(t("devices.removed"));
      void qc.invalidateQueries({ queryKey: ["devices"] });
      void qc.invalidateQueries({ queryKey: ["subscription"] });
    },
  });

  return (
    <>
      <PageHeader
        title={t("nav.devices")}
        description={sub.data ? t("devices.lead", { used: sub.data.devices_used, limit: sub.data.device_limit }) : t("devices.leadNoPlan")}
        actions={
          <Button variant="primary" onClick={() => setAdding(true)} disabled={!sub.data || full} title={full ? t("devices.full") : undefined}>
            {t("devices.add")}
          </Button>
        }
      />
      <Panel flush actions={<Checkbox label={t("devices.showRemoved")} checked={showRevoked} onChange={(e) => setShowRevoked(e.target.checked)} />}>
        <DataTable
          rows={devices.data}
          loading={devices.isLoading}
          error={devices.error}
          onRetry={() => void devices.refetch()}
          rowKey={(d) => d.id}
          columns={[
            {
              key: "name",
              header: t("devices.name"),
              primary: true,
              cell: (d) => (
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium">{d.name}</span>
                  {d.status === "active" && menu(d, true)}
                </div>
              ),
            },
            { key: "platform", header: t("devices.platform"), cell: (d) => t(`platform.${d.platform}`) },
            {
              key: "server",
              header: t("devices.server"),
              cell: (d) => {
                const c = connOf(d);
                if (!c) return <span className="text-muted">—</span>;
                return c.server ? `${regionName(c.server.country_code)} · ${c.server.city}` : <Status value={c.status} />;
              },
            },
            {
              key: "from",
              header: t("devices.connectedFrom"),
              cell: (d) =>
                d.last_ip == null && d.last_country == null && d.last_city == null ? (
                  <span className="text-muted">{t("location.noConnect")}</span>
                ) : (
                  <Origin ip={d.last_ip} country={d.last_country} city={d.last_city} viaNode={d.last_via_node} at={d.last_location_at} showIp={false} />
                ),
            },
            { key: "seen", header: t("devices.lastSeen"), cell: (d) => (d.last_seen_at ? <span title={dateTime(d.last_seen_at)}>{relative(d.last_seen_at)}</span> : <span className="text-muted">{t("devices.never")}</span>) },
            { key: "status", header: t("common.status"), cell: (d) => <Status value={d.status} /> },
            {
              key: "actions",
              header: <span className="sr-only">{t("common.actions")}</span>,
              desktopOnly: true,
              className: "w-12",
              cell: (d) => d.status === "active" && menu(d),
            },
          ]}
          empty={
            <Empty title={t("devices.none")} action={sub.data && <Button variant="primary" onClick={() => setAdding(true)}>{t("devices.add")}</Button>}>
              {t("devices.noneBody")}
            </Empty>
          }
          footer={<LocationNote mine />}
        />
      </Panel>

      <AddDevice open={adding} onClose={() => setAdding(false)} />

      <Dialog open={!!config} onOpenChange={(o) => !o && setConfig(null)} title={t("devices.newConfigTitle", { name: config?.name })} description={t("devices.newConfigLead")}>
        {config && <ConfigFlow device={config} onDone={() => setConfig(null)} />}
      </Dialog>

      <Dialog open={!!showing} onOpenChange={(o) => !o && setShowing(null)} title={t("devices.showConfigTitle", { name: showing?.name })}>
        {showing && <ShowConfig device={showing} onDone={() => setShowing(null)} />}
      </Dialog>

      <ConnectHistory device={history} onClose={() => setHistory(null)} />

      <Rename key={renaming?.id ?? "none"} device={renaming} onClose={() => setRenaming(null)} />

      <Dialog open={!!removing} onOpenChange={(o) => !o && (setRemoving(null), remove.reset())} title={t("devices.removeTitle", { name: removing?.name })}>
        <p className="text-sm text-ink-2">{t("devices.removeBody")}</p>
        <ErrorNote error={remove.error} className="mt-3" />
        <DialogActions>
          <Button onClick={() => setRemoving(null)}>{t("common.cancel")}</Button>
          <Button variant="danger" busy={remove.isPending} onClick={() => removing && remove.mutate(removing)}>
            {t("devices.remove")}
          </Button>
        </DialogActions>
      </Dialog>
    </>
  );
}

function RowMenu({
  onShow,
  onConfig,
  onRename,
  onHistory,
  onRemove,
  mobile,
}: {
  onShow?: () => void;
  onConfig: () => void;
  onRename: () => void;
  onHistory: () => void;
  onRemove: () => void;
  mobile?: boolean;
}) {
  const { t } = useTranslation();
  const item = "flex h-9 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-sm outline-none data-[highlighted]:bg-surface-2";
  return (
    <Menu.Root>
      <Menu.Trigger
        className={`rounded p-1.5 text-muted hover:bg-surface-2 hover:text-ink ${mobile ? "md:hidden" : ""}`}
        aria-label={t("common.actions")}
        onClick={(e) => e.stopPropagation()}
      >
        <MoreHorizontal size={18} />
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content align="end" sideOffset={4} className="z-50 min-w-44 rounded-[var(--radius-md)] border border-line bg-surface p-1 shadow-[0_8px_24px_rgba(0,0,0,0.14)]">
          {onShow && (
            <Menu.Item className={item} onSelect={onShow}>
              {t("devices.showConfig")}
            </Menu.Item>
          )}
          <Menu.Item className={item} onSelect={onConfig}>
            {t("devices.newConfig")}
          </Menu.Item>
          <Menu.Item className={item} onSelect={onHistory}>
            {t("devices.history")}
          </Menu.Item>
          <Menu.Item className={item} onSelect={onRename}>
            {t("devices.rename")}
          </Menu.Item>
          <Menu.Separator className="my-1 h-px bg-line" />
          <Menu.Item className={`${item} text-danger`} onSelect={onRemove}>
            {t("devices.remove")}
          </Menu.Item>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}

function guessPlatform(): Schemas["DevicePlatform"] {
  const ua = navigator.userAgent.toLowerCase();
  if (ua.includes("android")) return "android";
  if (/iphone|ipad/.test(ua)) return "ios";
  if (ua.includes("mac")) return "macos";
  if (ua.includes("win")) return "windows";
  return "linux";
}

function AddDevice({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const [step, setStep] = useState<"name" | "config">("name");
  const [name, setName] = useState("");
  const [platform, setPlatform] = useState<Schemas["DevicePlatform"]>(guessPlatform);
  const close = () => {
    onClose();
    setTimeout(() => {
      setStep("name");
      setName("");
    }, 200);
  };
  return (
    <Dialog open={open} onOpenChange={(o) => !o && close()} title={t("devices.addTitle")} description={step === "name" ? t("devices.addLead") : undefined}>
      {step === "name" ? (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            if (name.trim()) setStep("config");
          }}
        >
          <Field label={t("devices.name")} hint={t("devices.nameHint")}>
            {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} required autoFocus />}
          </Field>
          <Field label={t("devices.platform")}>
            {(p) => (
              <Select {...p} value={platform} onChange={(e) => setPlatform(e.target.value as Schemas["DevicePlatform"])}>
                {PLATFORMS.map((x) => (
                  <option key={x} value={x}>
                    {t(`platform.${x}`)}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <DialogActions>
            <Button onClick={close}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary">
              {t("common.next")}
            </Button>
          </DialogActions>
        </form>
      ) : (
        <ConfigFlow newDevice={{ name: name.trim(), platform }} onDone={close} />
      )}
    </Dialog>
  );
}

function Rename({ device, onClose }: { device: Device | null; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [name, setName] = useState(device?.name ?? "");
  const m = useMutation({
    mutationFn: () => unwrap(api.PATCH("/api/v1/devices/{deviceID}", { params: { path: { deviceID: device!.id } }, body: { name: name.trim() } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["devices"] });
      onClose();
    },
  });
  return (
    <Dialog
      open={!!device}
      onOpenChange={(o) => !o && onClose()}
      title={t("devices.rename")}
    >
      <form
        onSubmit={(e) => {
          e.preventDefault();
          m.mutate();
        }}
      >
        <Field label={t("devices.name")} error={fieldErrors(m.error).name}>
          {(p) => <Input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} required autoFocus />}
        </Field>
        {!fieldErrors(m.error).name && <ErrorNote error={m.error} className="mt-3" />}
        <DialogActions>
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" busy={m.isPending}>
            {t("common.save")}
          </Button>
        </DialogActions>
      </form>
    </Dialog>
  );
}
