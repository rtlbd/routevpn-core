import type { Schemas } from "@/api/client";

/** Backups page helpers (ADR-0042): staleness, restore requests, schedule. */

export type Operation = Schemas["BackupOperation"];
export type OperationKind = Operation["kind"];
export type OperationStatus = Operation["status"];
export type Provider = Schemas["BackupDestination"]["provider"];
export type LocalDump = Schemas["BackupLocalDump"];

const HOUR = 3_600_000;
/** A daily job is late after 26 hours, as RouteVPNBackupStale and RouteVPNOffsiteBackupStale. */
export const DAILY_LIMIT_MS = 26 * HOUR;
/** WAL is archived and copied every few minutes: late after 30 minutes, as RouteVPNWALArchiveStale and RouteVPNOffsiteWALStale. */
export const WAL_LIMIT_MS = 30 * 60_000;

export type Freshness = "none" | "fresh" | "stale";

/** Whether a "last done at" time is within its limit; `none` when it never happened. */
export function freshness(iso: string | null | undefined, limitMs: number, now = Date.now()): Freshness {
  if (!iso) return "none";
  const at = Date.parse(iso);
  if (Number.isNaN(at)) return "none";
  return now - at > limitMs ? "stale" : "fresh";
}

/** The later of some ISO times (null when none is set). */
export function newest(...isos: (string | null | undefined)[]): string | null {
  let best: string | null = null;
  for (const x of isos) if (x && (!best || Date.parse(x) > Date.parse(best))) best = x;
  return best;
}

/** WAL archiving fails when its last failure is newer than its last success. */
export function archiveFailing(lastArchive: string | null, lastFailure: string | null): boolean {
  if (!lastFailure) return false;
  return !lastArchive || Date.parse(lastFailure) > Date.parse(lastArchive);
}

export const isActive = (s: OperationStatus) => s === "queued" || s === "running";
export const isRestore = (k: OperationKind) => k === "restore_logical" || k === "restore_pitr";
/** Restores and test restores need backups:restore, also to cancel. */
export const needsRestorePermission = (k: OperationKind) => isRestore(k) || k === "verify_logical";

/** A test restore is due after 35 days, as RouteVPNBackupVerifyStale. */
export const VERIFY_LIMIT_MS = 35 * 24 * HOUR;

/** A logical dump's name, as the API accepts it. */
export const DUMP_NAME = /^routevpn-[0-9]{8}T[0-9]{6}Z$/;
export const isDumpName = (s: string) => DUMP_NAME.test(s.trim());

/** An age identity (the private key that opens encrypted backups). */
export const AGE_IDENTITY = /^AGE-SECRET-KEY-(PQ-)?1[0-9A-Z]{58}$/;
export const isAgeIdentity = (s: string) => AGE_IDENTITY.test(s.trim());

/** The time a dump name records (routevpn-20261216T034500Z), or null. */
export function dumpTime(name: string): string | null {
  const m = /^routevpn-(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z$/.exec(name.trim());
  if (!m) return null;
  const iso = `${m[1]}-${m[2]}-${m[3]}T${m[4]}:${m[5]}:${m[6]}Z`;
  return Number.isNaN(Date.parse(iso)) ? null : iso;
}

/**
 * A `datetime-local` value ("2026-12-16T09:45" or with seconds), read in
 * the browser's time zone, as RFC 3339 UTC in whole seconds; null if empty
 * or invalid.
 */
export function localToUtc(value: string): string | null {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/.test(value)) return null;
  const d = new Date(value); // no offset: local time (ECMAScript date-time form)
  if (Number.isNaN(d.getTime())) return null;
  d.setMilliseconds(0);
  return d.toISOString().replace(".000Z", "Z");
}

/** The latest value a `datetime-local` input may take: now, in local time. */
export function localNow(now = new Date()): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${p(now.getMonth() + 1)}-${p(now.getDate())}T${p(now.getHours())}:${p(now.getMinutes())}`;
}

export const isPast = (iso: string, now = Date.now()) => Date.parse(iso) < now;

/** "HH:MM", 24-hour, as the schedule takes it. */
export const HHMM = /^([01][0-9]|2[0-3]):[0-5][0-9]$/;

/** Day names from Sunday (0) to Saturday (6) in a locale. */
export function weekdayNames(locale: string): string[] {
  const f = new Intl.DateTimeFormat(locale, { weekday: "long", timeZone: "UTC" });
  // 2023-01-01 was a Sunday.
  return Array.from({ length: 7 }, (_, i) => f.format(new Date(Date.UTC(2023, 0, 1 + i))));
}

export const PROVIDERS: Provider[] = ["cloudflare_r2", "garage", "s3"];

/** The region the API uses when none is given, per provider. */
export const DEFAULT_REGION: Record<Provider, string> = { cloudflare_r2: "auto", garage: "garage", s3: "us-east-1" };

/** Example endpoints, shown as placeholders only. */
export const ENDPOINT_EXAMPLE: Record<Provider, string> = {
  cloudflare_r2: "https://<account-id>.r2.cloudflarestorage.com",
  garage: "https://s3.rtlbd.com",
  s3: "https://s3.example.net",
};

/**
 * After a provider change, the region field takes the new provider's
 * default unless the user typed a region of their own.
 */
export function regionFor(provider: Provider, current: string): string {
  const c = current.trim();
  if (c === "" || Object.values(DEFAULT_REGION).includes(c)) return DEFAULT_REGION[provider];
  return current;
}

export type RestoreDraft = {
  method: "logical" | "pitr";
  source: "local" | "destination";
  destinationId: string;
  dump: string;
  target: "latest" | "time";
  /** `datetime-local` input value. */
  when: string;
};

export const emptyDraft: RestoreDraft = { method: "logical", source: "local", destinationId: "", dump: "", target: "latest", when: "" };

/** Whether the restore needs the age identity: off-host copies and encrypted dumps are encrypted. */
export function needsIdentity(d: RestoreDraft, local: LocalDump[]): boolean {
  if (d.source === "destination") return true;
  if (d.method !== "logical") return false;
  return local.find((x) => x.name === d.dump.trim())?.encrypted ?? false;
}

export type DraftProblem = "destination" | "dump" | "dumpName" | "dumpMissing" | "time" | "future";

/** What is wrong with step 1 of the restore wizard, by field. */
export function draftProblems(d: RestoreDraft, local: LocalDump[], now = Date.now()): Partial<Record<"destination_id" | "dump" | "target_time", DraftProblem>> {
  const out: Partial<Record<"destination_id" | "dump" | "target_time", DraftProblem>> = {};
  if (d.source === "destination" && !d.destinationId) out.destination_id = "destination";
  if (d.method === "logical") {
    const name = d.dump.trim();
    if (!name) out.dump = "dump";
    else if (!isDumpName(name)) out.dump = "dumpName";
    else if (d.source === "local" && !local.some((x) => x.name === name)) out.dump = "dumpMissing";
  } else if (d.target === "time") {
    const utc = localToUtc(d.when);
    if (!utc) out.target_time = "time";
    else if (!isPast(utc, now)) out.target_time = "future";
  }
  return out;
}

export type RestoreSecrets = { reason: string; confirmDatabase: string; password: string; code: string; identity: string };
export type RestoreBody = {
  method: "logical" | "pitr";
  source: "local" | "destination";
  destination_id?: string;
  dump?: string;
  target?: "latest" | "time";
  target_time?: string;
  reason: string;
  confirm_database: string;
  password: string;
  code: string;
  age_identity?: string;
};

/** The request body: only the fields this kind of restore uses (the API rejects the others). */
export function restoreBody(d: RestoreDraft, s: RestoreSecrets): RestoreBody {
  const b: RestoreBody = {
    method: d.method,
    source: d.source,
    reason: s.reason.trim(),
    confirm_database: s.confirmDatabase,
    password: s.password,
    code: s.code.trim(),
  };
  if (d.source === "destination") b.destination_id = d.destinationId;
  if (d.method === "logical") b.dump = d.dump.trim();
  else {
    b.target = d.target;
    if (d.target === "time") b.target_time = localToUtc(d.when) ?? "";
  }
  const id = s.identity.trim();
  if (id) b.age_identity = id;
  return b;
}

/** The result of a `destination_list` operation, if it has the expected shape. */
export function listResult(r: Operation["result"]): { logical: string[]; base: string[] } | null {
  if (!r) return null;
  const strings = (v: unknown) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);
  if (!Array.isArray(r.logical) && !Array.isArray(r.base)) return null;
  return { logical: strings(r.logical).sort().reverse(), base: strings(r.base).sort().reverse() };
}

/** The result of a `destination_test` operation, if it has the expected shape. */
export function testResult(r: Operation["result"]): { bytes: number; seconds: number } | null {
  if (!r || typeof r.bytes !== "number" || typeof r.seconds !== "number") return null;
  return { bytes: r.bytes, seconds: r.seconds };
}

/** The settings' editable fields as form text, and back. */
export type ScheduleForm = {
  full_weekday: string;
  pitr_time: string;
  prune_time: string;
  logical_time: string;
  logical_keep_days: string;
  offsite_time: string;
  offsite_wal_minutes: string;
  pitr_keep_full: string;
};
export type Settings = Schemas["BackupSettings"];

export function toScheduleForm(s: Settings): ScheduleForm {
  return {
    full_weekday: String(s.full_weekday),
    pitr_time: s.pitr_time,
    prune_time: s.prune_time,
    logical_time: s.logical_time,
    logical_keep_days: String(s.logical_keep_days),
    offsite_time: s.offsite_time,
    offsite_wal_minutes: String(s.offsite_wal_minutes),
    pitr_keep_full: String(s.pitr_keep_full),
  };
}

const RANGES = { logical_keep_days: [1, 365], pitr_keep_full: [1, 52], offsite_wal_minutes: [1, 60], full_weekday: [0, 6] } as const;
const TIMES = ["pitr_time", "prune_time", "logical_time", "offsite_time"] as const;

/** Field problems of the schedule form: `time` (not HH:MM) or `range`. */
export function scheduleProblems(f: ScheduleForm): Partial<Record<keyof ScheduleForm, "time" | "range">> {
  const out: Partial<Record<keyof ScheduleForm, "time" | "range">> = {};
  for (const k of TIMES) if (!HHMM.test(f[k])) out[k] = "time";
  for (const [k, [lo, hi]] of Object.entries(RANGES) as [keyof typeof RANGES, readonly [number, number]][]) {
    const n = Number(f[k]);
    if (!/^\d+$/.test(f[k].trim()) || n < lo || n > hi) out[k] = "range";
  }
  return out;
}

export function scheduleBody(f: ScheduleForm, baseVersion: number) {
  return {
    base_version: baseVersion,
    full_weekday: Number(f.full_weekday),
    pitr_time: f.pitr_time,
    prune_time: f.prune_time,
    logical_time: f.logical_time,
    logical_keep_days: Number(f.logical_keep_days),
    offsite_time: f.offsite_time,
    offsite_wal_minutes: Number(f.offsite_wal_minutes),
    pitr_keep_full: Number(f.pitr_keep_full),
  };
}

export const sameSchedule = (a: ScheduleForm, b: ScheduleForm) => (Object.keys(a) as (keyof ScheduleForm)[]).every((k) => a[k].trim() === b[k].trim());

/**
 * The command that installs and starts the backup runner and the backup
 * timers on the database host (make backup-setup, scripts/backup-setup.sh).
 */
export const RUNNER_SETUP_COMMAND = "sudo make backup-setup";

/** What to test-restore: a dump on the host or in a destination. */
export type VerifyTarget = { source: "local" | "destination"; destinationId?: string; dump: string };

/** Whether a test restore needs the age identity: off-host copies and encrypted dumps are encrypted. */
export function verifyNeedsIdentity(v: VerifyTarget, local: LocalDump[]): boolean {
  if (v.source === "destination") return true;
  return local.find((x) => x.name === v.dump)?.encrypted ?? false;
}

export type VerifyBody = { source: "local" | "destination"; destination_id?: string; dump: string; password: string; code: string; age_identity?: string };

/** The request body of a test restore: only the fields it uses (the API rejects the others). */
export function verifyBody(v: VerifyTarget, s: { password: string; code: string; identity: string }): VerifyBody {
  const b: VerifyBody = { source: v.source, dump: v.dump, password: s.password, code: s.code.trim() };
  if (v.source === "destination" && v.destinationId) b.destination_id = v.destinationId;
  const id = s.identity.trim();
  if (id) b.age_identity = id;
  return b;
}

/** The tables whose rows a dump counts (scripts/backup.sh), in its order. */
const COUNTED = ["users", "subscriptions", "devices", "vpn_peers", "audit_logs", "transactions", "usage_ledger", "jobs"];

export type VerifyResult = {
  dump: string | null;
  seconds: number | null;
  schemaVersion: number | null;
  migratedTo: number | null;
  rows: [string, number][];
  auditEntries: number | null;
};

/** The result of a successful `verify_logical` operation, if it has the expected shape. */
export function verifyResult(r: Operation["result"]): VerifyResult | null {
  if (!r || typeof r.row_counts !== "object" || r.row_counts === null || Array.isArray(r.row_counts)) return null;
  const n = (v: unknown) => (typeof v === "number" && Number.isFinite(v) ? v : null);
  const at = (t: string) => (COUNTED.indexOf(t) + COUNTED.length + 1) % (COUNTED.length + 1); // unknown tables last
  const rows = Object.entries(r.row_counts as Record<string, unknown>)
    .filter((e): e is [string, number] => typeof e[1] === "number")
    .sort(([a], [b]) => at(a) - at(b) || a.localeCompare(b));
  return {
    dump: typeof r.dump === "string" ? r.dump : null,
    seconds: n(r.seconds),
    schemaVersion: n(r.schema_version),
    migratedTo: n(r.migrated_to),
    rows,
    auditEntries: n(r.audit_entries),
  };
}
