import { useQuery } from "@tanstack/react-query";

/** The dashboard's own version, fixed at build time ("dev" for a local build). */
export const APP_VERSION: string = typeof __APP_VERSION__ === "string" && __APP_VERSION__ ? __APP_VERSION__ : "dev";

const RELEASE = /^v?(\d+)\.(\d+)\.(\d+)(?:[-+].*)?$/;

/** A release version ("v0.2.7", "0.2.7", "v1.0.0-rc.1"), not "dev" or an empty string. */
export const isRelease = (v: string | null | undefined): v is string => !!v && RELEASE.test(v.trim());

/** The version without a leading "v", for comparing. */
export const normVersion = (v: string): string => v.trim().replace(/^v(?=\d)/, "");

/** Whether two versions name the same build, ignoring a leading "v". */
export const sameVersion = (a: string, b: string): boolean => normVersion(a) === normVersion(b);

/**
 * Orders versions by their numbers (1.10.0 after 1.9.0); a pre-release
 * comes before its release. Negative when a is older than b.
 */
export function compareVersions(a: string, b: string): number {
  const pa = normVersion(a).split(/[-+]/, 1)[0]!.split(".");
  const pb = normVersion(b).split(/[-+]/, 1)[0]!.split(".");
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const x = Number(pa[i] ?? 0);
    const y = Number(pb[i] ?? 0);
    if (Number.isNaN(x) || Number.isNaN(y)) return normVersion(a).localeCompare(normVersion(b), "en", { numeric: true });
    if (x !== y) return x - y;
  }
  const preA = normVersion(a).includes("-");
  const preB = normVersion(b).includes("-");
  if (preA !== preB) return preA ? -1 : 1;
  return normVersion(a).localeCompare(normVersion(b), "en", { numeric: true });
}

/** Two release versions that differ; false when either is "dev" or unknown. */
export const releasesDiffer = (a: string | null | undefined, b: string | null | undefined): boolean =>
  isRelease(a) && isRelease(b) && !sameVersion(a, b);

/** The version a /version.json body names, or null. */
export function servedVersion(body: unknown): string | null {
  if (typeof body !== "object" || body === null) return null;
  const v = (body as { version?: unknown }).version;
  return typeof v === "string" && v.trim() ? v.trim() : null;
}

/**
 * The dashboard version Nginx serves now (/version.json, written by the
 * build), when it is a release other than the one this tab runs; else null.
 * Asked every ten minutes and when the window gets focus; a local build
 * ("dev") never asks. /version.json is a static file, not the API.
 */
export function useNewerDashboard(): string | null {
  const q = useQuery({
    queryKey: ["version.json"],
    queryFn: async () => {
      const r = await fetch("/version.json", { cache: "no-store", credentials: "same-origin" });
      if (!r.ok) return null;
      return servedVersion(await r.json().catch(() => null));
    },
    enabled: isRelease(APP_VERSION),
    refetchInterval: 10 * 60_000,
    refetchOnWindowFocus: true,
    staleTime: 60_000,
    retry: false,
  });
  return releasesDiffer(q.data, APP_VERSION) ? (q.data ?? null) : null;
}
