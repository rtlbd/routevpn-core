import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { place, relative } from "@/lib/format";
import { Badge } from "@/ui";

/**
 * True when a session's location is more than ten minutes older than its
 * last activity: requests through one of our nodes update the address but
 * keep the previous location (ADR-0049).
 */
export const staleLocation = (seen: string, at: string | null) => !!at && Date.parse(seen) - Date.parse(at) > 600_000;

/**
 * Where a request came from: the place Cloudflare reported and, below it,
 * the address. Block lines, so the alignment follows the cell (left in a
 * table, right in a phone card).
 *
 * - `viaNode`: the request came through one of our nodes, so the place (if
 *   any) is from an earlier request and is shown as "Last known" with its age.
 * - `stale`: the place is older than the address; shown with its age.
 */
export function Origin({
  ip,
  country,
  city,
  viaNode,
  at,
  stale,
  showIp = true,
}: {
  ip?: string | null;
  country: string | null;
  city: string | null;
  viaNode?: boolean | null;
  at?: string | null;
  stale?: boolean;
  showIp?: boolean;
}): ReactNode {
  const { t } = useTranslation();
  const where = place(country, city);
  const lastKnown = (p: string) => t("location.lastKnown", { place: p, when: relative(at) });

  let line: ReactNode;
  if (viaNode) {
    line = (
      <>
        <Badge dot={false}>{t("location.viaVpn")}</Badge>{" "}
        {where ? lastKnown(where) : <span className="text-muted">{t("location.notRecorded")}</span>}
      </>
    );
  } else if (where) {
    line = stale ? lastKnown(where) : where;
  } else if (ip) {
    line = <span className="text-muted">{t("location.unknown")}</span>;
  } else {
    line = <span className="text-muted">—</span>;
  }

  return (
    <span className="block">
      <span className="block">{line}</span>
      {showIp && ip && (
        <span className="block font-mono text-[12.5px] text-muted" translate="no">
          {ip}
        </span>
      )}
    </span>
  );
}

/** The one note per screen that says where locations come from (ADR-0049 §2). */
export function LocationNote({ mine }: { mine?: boolean }): ReactNode {
  const { t } = useTranslation();
  return <p className="border-t border-line px-4 py-2.5 text-[12.5px] text-muted">{mine ? t("location.noteMine") : t("location.noteStaff")}</p>;
}

/**
 * Where a VPN connection comes from, as its server saw it (ADR-0058): the
 * country, the address below it and, when the device changed networks, the
 * address the session started with. A dash when no address was reported.
 */
export function VpnOrigin({
  ip,
  country,
  firstIp,
  firstCountry,
}: {
  ip: string | null;
  country: string | null;
  firstIp?: string | null;
  firstCountry?: string | null;
}): ReactNode {
  const { t } = useTranslation();
  if (!ip) return <span className="text-muted">—</span>;
  const firstPlace = firstCountry !== country && place(firstCountry);
  return (
    <span className="block break-words md:max-w-60">
      <span className="block">{place(country) ?? <span className="text-muted">{t("location.unknown")}</span>}</span>
      <span className="block font-mono text-[12.5px] text-muted" translate="no">
        {ip}
      </span>
      {firstIp && firstIp !== ip && (
        <span className="mt-0.5 block text-[12.5px] text-muted">
          {t("location.first")}: {firstPlace && `${firstPlace} · `}
          <span className="font-mono" translate="no">
            {firstIp}
          </span>
        </span>
      )}
    </span>
  );
}

/** The one note under a list with `VpnOrigin`. The list's licence requires the link (ADR-0058 §5). */
export function VpnOriginNote(): ReactNode {
  const { t } = useTranslation();
  return (
    <p className="border-t border-line px-4 py-2.5 text-[12.5px] text-muted">
      {t("location.noteVpn")}{" "}
      <a
        href="https://db-ip.com"
        target="_blank"
        rel="noopener noreferrer"
        className="whitespace-nowrap underline decoration-line-strong underline-offset-2 hover:decoration-ink"
      >
        {t("location.dbIp")}
      </a>
    </p>
  );
}
