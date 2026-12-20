import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "@/api/client";
import { bytes, dateTime, decimal2, num, relative } from "@/lib/format";
import { diskPercent, engineBackend, isDiskHigh, isLoadHigh } from "@/lib/nodemetrics";
import { cx, DefList, Panel } from "@/ui";
import { currentBeat } from "./Nodes";

export const uptime = (s: number) => {
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  return d ? `${d}d ${h}h` : `${h}h ${Math.floor((s % 3600) / 60)}m`;
};

/** A bar for a share in use: ink, or the warning tone when high. */
function Bar({ pct, high }: { pct: number; high?: boolean }) {
  return (
    <span className="mb-1 block h-1.5 overflow-hidden rounded-full bg-surface-2" aria-hidden>
      <span className={cx("block h-full", high ? "bg-warn" : "bg-ink-2")} style={{ width: `${Math.max(0, Math.min(100, pct))}%` }} />
    </span>
  );
}

/**
 * What the node's Agent reports about its host: the latest heartbeat's
 * figures and the host facts (Agent 0.1.3 and later). Unknown values read
 * "—"; an older Agent gets a note instead of empty rows.
 */
export function NodeSystem({ node: n, className }: { node: Schemas["Node"]; className?: string }) {
  const { t } = useTranslation();
  const hb = n.latest_heartbeat;
  const sys = n.system;
  const host = hb?.host ?? null;
  const live = currentBeat(n) != null;
  const dash = <span className="text-muted">—</span>;
  const monoText = "font-mono text-[12.5px]";
  const or = (v: string | null | undefined, mono = false): ReactNode => (v ? <span className={cx(mono && monoText)}>{v}</span> : dash);
  const cores = sys?.cpu_cores ?? null;
  const memPct = hb && hb.memory_total_bytes ? (hb.memory_used_bytes / hb.memory_total_bytes) * 100 : null;
  const disk = diskPercent(host?.disk_used_bytes, host?.disk_total_bytes);
  const diskHigh = isDiskHigh(disk);
  const loadHigh = isLoadHigh(host?.load_1m, cores);
  const started = hb ? new Date(Date.parse(hb.received_at) - hb.uptime_seconds * 1000).toISOString() : null;
  const cpu = [sys?.cpu_model, cores ? t("nodes.cores", { count: cores, n: num(cores) }) : null].filter(Boolean).join(" · ");
  const versions = [sys?.panel_version, sys?.xray_version].map((v) => v ?? "—").join(" · ");
  const engine = engineBackend(sys?.engine_backend, sys?.awg_version);
  return (
    <Panel title={t("nodes.system.title")} className={className} actions={hb && <span className="text-[12.5px] text-muted">{t("nodes.system.reported", { when: relative(hb.received_at) })}</span>}>
      {!sys && !host && <p className="mb-3 text-sm text-muted">{t("nodes.system.none")}</p>}
      {hb && !live && <p className="mb-3 text-sm text-warn">{t("nodes.system.silent")}</p>}
      <DefList
        items={[
          [t("nodes.system.os"), or(sys?.os_name)],
          [t("nodes.system.kernel"), sys?.kernel_release || sys?.architecture ? or([sys?.kernel_release, sys?.architecture].filter(Boolean).join(" · "), true) : dash],
          [t("nodes.system.cpu"), or(cpu)],
          [
            t("nodes.system.memory"),
            hb ? (
              <span className="block">
                {memPct != null && <Bar pct={memPct} />}
                <span className="num">
                  {t("nodes.usedOf", { used: bytes(hb.memory_used_bytes), total: bytes(hb.memory_total_bytes) })}
                  {host && (
                    <span className="text-muted">
                      {" · "}
                      {host.swap_total_bytes ? t("nodes.system.swap", { used: bytes(host.swap_used_bytes), total: bytes(host.swap_total_bytes) }) : t("nodes.system.noSwap")}
                    </span>
                  )}
                </span>
              </span>
            ) : (
              dash
            ),
          ],
          [
            t("nodes.system.disk"),
            host && disk != null ? (
              <span className="block">
                <Bar pct={disk} high={diskHigh} />
                <span className={cx("num", diskHigh && "text-warn")}>
                  {t("nodes.usedOf", { used: bytes(host.disk_used_bytes), total: bytes(host.disk_total_bytes) })} ({num(Math.round(disk))}%)
                  {diskHigh && <span className="sr-only"> ({t("nodes.diskHigh")})</span>}
                </span>
              </span>
            ) : (
              dash
            ),
          ],
          [
            t("nodes.system.load"),
            host ? (
              <span className={cx("num", loadHigh && "text-warn")}>
                {t("nodes.system.loadValue", { m1: decimal2(host.load_1m), m5: decimal2(host.load_5m), m15: decimal2(host.load_15m) })}
                {loadHigh && <span className="sr-only"> ({t("nodes.loadHigh")})</span>}
              </span>
            ) : (
              dash
            ),
          ],
          [t("nodes.system.network"), hb ? <span className="num">{t("nodes.system.networkValue", { rx: bytes(hb.rx_bytes_per_second), tx: bytes(hb.tx_bytes_per_second) })}</span> : dash],
          [t("nodes.agent"), or(n.agent_version, true)],
          [
            t("nodes.system.engine"),
            !engine ? (
              dash
            ) : engine.kind === "xui" ? (
              t("nodes.system.engineXui")
            ) : engine.kind === "awg" ? (
              <span>
                {t("nodes.system.engineAwg")}
                {engine.version && (
                  <>
                    {" "}
                    <span className={monoText}>{engine.version}</span>
                  </>
                )}
              </span>
            ) : (
              <span className={monoText}>{engine.value}</span>
            ),
          ],
          [t("nodes.system.panel"), sys?.panel_version || sys?.xray_version ? or(versions, true) : dash],
          [t("nodes.system.started"), hb && started ? <span className="num">{t("nodes.system.startedValue", { when: dateTime(started), up: uptime(hb.uptime_seconds) })}</span> : dash],
        ]}
      />
    </Panel>
  );
}
