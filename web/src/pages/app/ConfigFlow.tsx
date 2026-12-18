import { regionName } from "@/lib/format";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import QRCode from "qrcode";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, idem, unwrap, type Schemas } from "@/api/client";
import { confFileName, download } from "@/lib/wg";
import { Button, ErrorNote, Field, Select } from "@/ui";

type Device = Schemas["Device"];

/**
 * Registers a device, or gives it a new key, with a key pair the server
 * generates and keeps (ADR-0034); connects it, waits for the server to
 * provision the peer and then shows the complete configuration. It can be
 * shown again later from the device list (ShowConfig).
 */
export function ConfigFlow({
  device,
  newDevice,
  onDone,
}: {
  /** Rotate this device's key. */
  device?: Device;
  /** Or register a new one. */
  newDevice?: { name: string; platform: Schemas["DevicePlatform"] };
  onDone: () => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [region, setRegion] = useState("");
  const [phase, setPhase] = useState<"choose" | "working" | "ready" | "error">("choose");
  const [error, setError] = useState<unknown>(null);
  const [conf, setConf] = useState<{ text: string; name: string } | null>(null);
  const servers = useQuery({ queryKey: ["servers"], queryFn: () => unwrap(api.GET("/api/v1/vpn/servers")).then((r) => r.data) });
  const alive = useRef(true);
  // Set again on mount: StrictMode mounts twice in development.
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  async function run() {
    setPhase("working");
    setError(null);
    try {
      let dev: Device;
      if (newDevice) {
        dev = (await unwrap(api.POST("/api/v1/devices", { params: { header: idem() }, body: newDevice }))).data;
      } else {
        dev = (
          await unwrap(
            api.POST("/api/v1/devices/{deviceID}/keys", {
              params: { path: { deviceID: device!.id }, header: idem() },
              body: {},
            }),
          )
        ).data;
      }
      void qc.invalidateQueries({ queryKey: ["devices"] });
      let c = (
        await unwrap(
          api.POST("/api/v1/vpn/connect", {
            params: { header: idem() },
            body: region ? { device_id: dev.id, region_code: region } : { device_id: dev.id },
          }),
        )
      ).data;
      // Provisioning is asynchronous: poll until the peer is active.
      const started = Date.now();
      while (c.status === "provisioning" && alive.current) {
        if (Date.now() - started > 90_000) throw new Error("timeout");
        await new Promise((r) => setTimeout(r, 1500));
        c = (await unwrap(api.GET("/api/v1/vpn/connections/{connectionID}", { params: { path: { connectionID: c.id } } }))).data;
      }
      if (c.status !== "active") throw new Error(c.status);
      const full = (await unwrap(api.GET("/api/v1/devices/{deviceID}/config", { params: { path: { deviceID: dev.id } } }))).data;
      setConf({ text: full.text, name: confFileName(dev.name) });
      setPhase("ready");
      void qc.invalidateQueries({ queryKey: ["connections"] });
    } catch (e) {
      setError(e);
      setPhase("error");
      void qc.invalidateQueries({ queryKey: ["devices"] });
    }
  }

  if (phase === "ready" && conf) return <ConfigReady conf={conf} onDone={onDone} />;

  return (
    <div className="flex flex-col gap-4">
      <Field label={t("connect.region")} hint={t("connect.regionHint")}>
        {(p) => (
          <Select {...p} value={region} onChange={(e) => setRegion(e.target.value)} disabled={phase === "working"}>
            <option value="">{t("connect.auto")}</option>
            {servers.data
              ?.filter((s) => s.allowed)
              .map((s) => (
                <option key={s.region_code} value={s.region_code}>
                  {regionName(s.country_code)} · {s.cities.join(", ")}
                </option>
              ))}
          </Select>
        )}
      </Field>
      {phase === "working" && <p className="text-sm text-muted">{t("connect.working")}</p>}
      {phase === "error" && (error instanceof Error && error.message === "timeout" ? (
        <p className="text-sm text-danger">{t("connect.timeout")}</p>
      ) : (
        <ErrorNote error={error} />
      ))}
      <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
        <Button onClick={onDone} disabled={phase === "working"}>
          {t("common.cancel")}
        </Button>
        <Button variant="primary" busy={phase === "working"} onClick={() => void run()}>
          {phase === "error" ? t("common.retry") : t("connect.create")}
        </Button>
      </div>
    </div>
  );
}

/**
 * The device's configuration (with its private key) for one device, shown
 * again on request. The answer is never kept in the query cache.
 */
export function ShowConfig({ device, onDone }: { device: Device; onDone: () => void }) {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["device-config", device.id],
    queryFn: () => unwrap(api.GET("/api/v1/devices/{deviceID}/config", { params: { path: { deviceID: device.id } } })).then((r) => r.data),
    gcTime: 0,
    staleTime: 0,
    retry: false,
  });
  if (q.isPending) return <p className="text-sm text-muted">{t("common.loading")}</p>;
  if (q.isError)
    return (
      <div className="flex flex-col gap-4">
        <ErrorNote error={q.error} />
        <div className="flex justify-end">
          <Button onClick={onDone}>{t("common.close")}</Button>
        </div>
      </div>
    );
  return <ConfigReady conf={{ text: q.data.text, name: confFileName(device.name) }} onDone={onDone} />;
}

function ConfigReady({ conf, onDone }: { conf: { text: string; name: string }; onDone: () => void }) {
  const { t } = useTranslation();
  const [qr, setQr] = useState<string>("");
  const [show, setShow] = useState(false);
  useEffect(() => {
    void QRCode.toDataURL(conf.text, { errorCorrectionLevel: "M", margin: 1, width: 640 }).then(setQr);
  }, [conf.text]);
  return (
    <div className="flex flex-col gap-4">
      <p className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">{t("connect.keepPrivate")}</p>
      <div className="grid gap-4 sm:grid-cols-[200px_1fr] sm:items-start">
        <div className="mx-auto w-52 rounded-[var(--radius)] border border-line bg-white p-2 sm:w-full">
          {qr && <img src={qr} alt={t("connect.qrAlt")} className="block w-full [image-rendering:pixelated]" />}
        </div>
        <div className="flex flex-col gap-2 text-sm">
          <p className="text-ink-2">{t("connect.howTo")}</p>
          <Button variant="primary" onClick={() => download(conf.name, conf.text)}>
            {t("connect.download", { name: conf.name })}
          </Button>
          <Button variant="ghost" size="sm" onClick={() => setShow((s) => !s)}>
            {show ? t("connect.hideText") : t("connect.showText")}
          </Button>
        </div>
      </div>
      {show && (
        <pre className="max-h-56 overflow-auto rounded-[var(--radius)] border border-line bg-surface-2 p-3 font-mono text-[12px] leading-relaxed">{conf.text}</pre>
      )}
      <div className="flex justify-end">
        <Button onClick={onDone}>{t("connect.saved")}</Button>
      </div>
    </div>
  );
}
