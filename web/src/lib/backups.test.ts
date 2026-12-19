import { describe, expect, it } from "vitest";
import i18n from "@/i18n";
import {
  archiveFailing,
  DAILY_LIMIT_MS,
  draftProblems,
  dumpTime,
  emptyDraft,
  freshness,
  isAgeIdentity,
  isDumpName,
  listResult,
  localNow,
  localToUtc,
  needsIdentity,
  needsRestorePermission,
  newest,
  regionFor,
  restoreBody,
  scheduleBody,
  scheduleProblems,
  testResult,
  toScheduleForm,
  WAL_LIMIT_MS,
  weekdayNames,
  type LocalDump,
  type RestoreDraft,
  VERIFY_LIMIT_MS,
  verifyBody,
  verifyNeedsIdentity,
  verifyResult,
} from "./backups";

const now = Date.parse("2026-12-17T12:00:00Z");
const ago = (ms: number) => new Date(now - ms).toISOString();
const dumps: LocalDump[] = [
  { name: "routevpn-20261216T034500Z", bytes: 1024, encrypted: true, modified_at: "2026-12-16T03:46:00Z" },
  { name: "routevpn-20261215T034500Z", bytes: 1024, encrypted: false, modified_at: "2026-12-15T03:46:00Z" },
];
const draft = (d: Partial<RestoreDraft>): RestoreDraft => ({ ...emptyDraft, ...d });
const secrets = { reason: " drill ", confirmDatabase: "routevpn", password: "pw", code: " 123456 ", identity: "" };
const IDENTITY = "AGE-SECRET-KEY-1" + "Q".repeat(58);

describe("staleness, as the Prometheus alerts", () => {
  it("is late after 26 hours for daily backups", () => {
    expect(freshness(ago(25 * 3_600_000), DAILY_LIMIT_MS, now)).toBe("fresh");
    expect(freshness(ago(27 * 3_600_000), DAILY_LIMIT_MS, now)).toBe("stale");
  });
  it("is late after 30 minutes for WAL", () => {
    expect(freshness(ago(29 * 60_000), WAL_LIMIT_MS, now)).toBe("fresh");
    expect(freshness(ago(31 * 60_000), WAL_LIMIT_MS, now)).toBe("stale");
  });
  it("says none when it never happened", () => {
    expect(freshness(null, WAL_LIMIT_MS, now)).toBe("none");
    expect(freshness(undefined, WAL_LIMIT_MS, now)).toBe("none");
  });
  it("judges base backups by the newest of full and incremental", () => {
    expect(newest(null, "2026-12-10T00:00:00Z", "2026-12-16T00:00:00Z")).toBe("2026-12-16T00:00:00Z");
    expect(newest(null, undefined)).toBeNull();
  });
  it("sees archiving fail when the last failure is newer than the last success", () => {
    expect(archiveFailing("2026-12-17T11:00:00Z", "2026-12-17T11:30:00Z")).toBe(true);
    expect(archiveFailing("2026-12-17T11:30:00Z", "2026-12-17T11:00:00Z")).toBe(false);
    expect(archiveFailing(null, "2026-12-17T11:00:00Z")).toBe(true);
    expect(archiveFailing("2026-12-17T11:00:00Z", null)).toBe(false);
  });
});

describe("names and keys", () => {
  it("accepts only routevpn-YYYYMMDDTHHMMSSZ dump names", () => {
    expect(isDumpName("routevpn-20261216T034500Z")).toBe(true);
    expect(isDumpName(" routevpn-20261216T034500Z ")).toBe(true);
    expect(isDumpName("routevpn-20261216T034500")).toBe(false);
    expect(isDumpName("routevpn-20261216T034500Z.dump")).toBe(false);
    expect(isDumpName("../routevpn-20261216T034500Z")).toBe(false);
  });
  it("reads the time from a dump name", () => {
    expect(dumpTime("routevpn-20261216T034500Z")).toBe("2026-12-16T03:45:00Z");
    expect(dumpTime("nope")).toBeNull();
  });
  it("recognises an age identity", () => {
    expect(isAgeIdentity(IDENTITY)).toBe(true);
    expect(isAgeIdentity(`  ${IDENTITY}\n`)).toBe(true);
    expect(isAgeIdentity("age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p")).toBe(false);
    expect(isAgeIdentity(IDENTITY.slice(0, -1))).toBe(false);
    // age 1.4 and later make a post-quantum (ML-KEM-768 + X25519) key by default.
    expect(isAgeIdentity("AGE-SECRET-KEY-PQ-1" + "Q".repeat(58))).toBe(true);
    expect(isAgeIdentity("AGE-SECRET-KEY-PQ-1" + "Q".repeat(57))).toBe(false);
  });
});

describe("point-in-time input", () => {
  it("reads a datetime-local value in the browser's zone and sends UTC in whole seconds", () => {
    const local = "2026-12-16T09:45";
    const expected = new Date(2026, 11, 16, 9, 45, 0).toISOString().replace(".000Z", "Z");
    expect(localToUtc(local)).toBe(expected);
    expect(localToUtc("2026-12-16T09:45:30")).toMatch(/:30Z$/);
    expect(localToUtc("")).toBeNull();
    expect(localToUtc("16/12/2026 09:45")).toBeNull();
  });
  it("round-trips the input's maximum", () => {
    const d = new Date(2026, 0, 2, 3, 4);
    expect(localNow(d)).toBe("2026-01-02T03:04");
  });
  it("rejects a time in the future", () => {
    const future = localNow(new Date(now + 3_600_000));
    expect(draftProblems(draft({ method: "pitr", target: "time", when: future }), dumps, now)).toEqual({ target_time: "future" });
    const past = localNow(new Date(now - 3_600_000));
    expect(draftProblems(draft({ method: "pitr", target: "time", when: past }), dumps, now)).toEqual({});
    expect(draftProblems(draft({ method: "pitr", target: "time", when: "" }), dumps, now)).toEqual({ target_time: "time" });
    expect(draftProblems(draft({ method: "pitr", target: "latest" }), dumps, now)).toEqual({});
  });
});

describe("restore wizard", () => {
  it("checks the dump and destination", () => {
    expect(draftProblems(draft({}), dumps)).toEqual({ dump: "dump" });
    expect(draftProblems(draft({ dump: "x" }), dumps)).toEqual({ dump: "dumpName" });
    expect(draftProblems(draft({ dump: "routevpn-20200101T000000Z" }), dumps)).toEqual({ dump: "dumpMissing" });
    expect(draftProblems(draft({ dump: dumps[0]!.name }), dumps)).toEqual({});
    // Off-host: any well-formed name; the destination is required.
    expect(draftProblems(draft({ source: "destination", dump: "routevpn-20200101T000000Z" }), dumps)).toEqual({ destination_id: "destination" });
  });
  it("asks for the identity for off-host sources and encrypted dumps", () => {
    expect(needsIdentity(draft({ source: "destination", method: "pitr" }), dumps)).toBe(true);
    expect(needsIdentity(draft({ dump: dumps[0]!.name }), dumps)).toBe(true);
    expect(needsIdentity(draft({ dump: dumps[1]!.name }), dumps)).toBe(false);
    expect(needsIdentity(draft({ method: "pitr" }), dumps)).toBe(false);
  });
  it("sends only the fields the kind of restore uses", () => {
    expect(restoreBody(draft({ dump: dumps[1]!.name, destinationId: "ignored", when: "2026-01-01T00:00" }), secrets)).toEqual({
      method: "logical", source: "local", dump: dumps[1]!.name, reason: "drill", confirm_database: "routevpn", password: "pw", code: "123456",
    });
    expect(restoreBody(draft({ method: "pitr", source: "destination", destinationId: "d1", dump: "ignored" }), { ...secrets, identity: ` ${IDENTITY} ` })).toEqual({
      method: "pitr", source: "destination", destination_id: "d1", target: "latest", reason: "drill", confirm_database: "routevpn", password: "pw", code: "123456", age_identity: IDENTITY,
    });
    const b = restoreBody(draft({ method: "pitr", target: "time", when: "2026-12-16T09:45" }), secrets);
    expect(b.target).toBe("time");
    expect(b.target_time).toBe(localToUtc("2026-12-16T09:45"));
    expect(b).not.toHaveProperty("dump");
  });
});

describe("operation results", () => {
  it("reads a listing newest first and ignores junk", () => {
    expect(listResult({ logical: ["routevpn-20261215T034500Z", "routevpn-20261216T034500Z", 3], base: ["20261213T023000Z-full"] })).toEqual({
      logical: ["routevpn-20261216T034500Z", "routevpn-20261215T034500Z"],
      base: ["20261213T023000Z-full"],
    });
    expect(listResult(null)).toBeNull();
    expect(listResult({ other: 1 })).toBeNull();
  });
  it("reads a test result", () => {
    expect(testResult({ bytes: 1024, seconds: 0.4 })).toEqual({ bytes: 1024, seconds: 0.4 });
    expect(testResult({ bytes: "1024" })).toBeNull();
  });
});

describe("schedule", () => {
  const s = { logical_keep_days: 14, pitr_keep_full: 2, full_weekday: 0, pitr_time: "02:30", prune_time: "03:15", logical_time: "03:45", offsite_time: "04:15", offsite_wal_minutes: 5, version: 3, updated_at: "2026-12-01T00:00:00Z", updated_by: null };
  it("round-trips the settings", () => {
    expect(scheduleBody(toScheduleForm(s), 3)).toEqual({ base_version: 3, logical_keep_days: 14, pitr_keep_full: 2, full_weekday: 0, pitr_time: "02:30", prune_time: "03:15", logical_time: "03:45", offsite_time: "04:15", offsite_wal_minutes: 5 });
    expect(scheduleProblems(toScheduleForm(s))).toEqual({});
  });
  it("finds bad times and ranges", () => {
    const f = { ...toScheduleForm(s), pitr_time: "24:00", logical_keep_days: "0", offsite_wal_minutes: "61", pitr_keep_full: "2.5" };
    expect(scheduleProblems(f)).toEqual({ pitr_time: "time", logical_keep_days: "range", offsite_wal_minutes: "range", pitr_keep_full: "range" });
  });
  it("names the days from Sunday in both languages", () => {
    expect(weekdayNames("en-GB")).toEqual(["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"]);
    const bn = weekdayNames("bn-BD");
    expect(bn).toHaveLength(7);
    expect(bn[0]).toBe("রবিবার");
  });
});

describe("destinations", () => {
  it("fills the provider's default region unless one was typed", () => {
    expect(regionFor("cloudflare_r2", "")).toBe("auto");
    expect(regionFor("garage", "auto")).toBe("garage");
    expect(regionFor("s3", "garage")).toBe("us-east-1");
    expect(regionFor("garage", "eu-central-1")).toBe("eu-central-1");
  });
});

describe("database_restore notification", () => {
  const data = { occurred_at: "16 Dec 2026, 04:00", method: "pitr", requested_by: "ops@example.net", operation_id: "x" };
  it.each(["en", "bn"])("reads per outcome in %s", async (lng) => {
    const t = i18n.getFixedT(lng);
    for (const outcome of ["requested", "succeeded", "failed"]) {
      const text = t("notifications.t.database_restore", { ...data, outcome });
      expect(text).not.toContain("$t(");
      expect(text).not.toContain("{{");
      expect(text).toContain("ops@example.net");
      expect(text).toBe(t(`notifications.restore.${outcome}`, data));
    }
    expect(t("notifications.t.database_restore", { ...data, outcome: "succeeded", method: "logical" })).toContain(t("notifications.restore.method_logical"));
  });
});

describe("test restores", () => {
  const key = "AGE-SECRET-KEY-1" + "Q".repeat(58);
  const local = [
    { name: "routevpn-20261216T034500Z", bytes: 1, encrypted: true, modified_at: "2026-12-16T03:45:10Z" },
    { name: "routevpn-20261215T034500Z", bytes: 1, encrypted: false, modified_at: "2026-12-15T03:45:10Z" },
  ];

  it("asks for the key of encrypted dumps and off-host copies only", () => {
    expect(verifyNeedsIdentity({ source: "local", dump: "routevpn-20261216T034500Z" }, local)).toBe(true);
    expect(verifyNeedsIdentity({ source: "local", dump: "routevpn-20261215T034500Z" }, local)).toBe(false);
    expect(verifyNeedsIdentity({ source: "destination", destinationId: "d", dump: "routevpn-20261215T034500Z" }, local)).toBe(true);
  });

  it("builds the request body with only the fields used", () => {
    expect(verifyBody({ source: "local", destinationId: "d", dump: "routevpn-20261215T034500Z" }, { password: "p", code: " 123456 ", identity: " " })).toEqual({
      source: "local",
      dump: "routevpn-20261215T034500Z",
      password: "p",
      code: "123456",
    });
    expect(verifyBody({ source: "destination", destinationId: "d", dump: "routevpn-20261215T034500Z" }, { password: "p", code: "1", identity: `${key}\n` })).toEqual({
      source: "destination",
      destination_id: "d",
      dump: "routevpn-20261215T034500Z",
      password: "p",
      code: "1",
      age_identity: key,
    });
  });

  it("reads a test restore's result defensively", () => {
    expect(verifyResult(null)).toBeNull();
    expect(verifyResult({ bytes: 1 })).toBeNull();
    expect(verifyResult({ row_counts: [1] })).toBeNull();
    expect(
      verifyResult({ dump: "routevpn-20261215T034500Z", seconds: 5, schema_version: 45, migrated_to: 46, row_counts: { users: 3, devices: "x" }, audit_entries: 12 }),
    ).toEqual({ dump: "routevpn-20261215T034500Z", seconds: 5, schemaVersion: 45, migratedTo: 46, rows: [["users", 3]], auditEntries: 12 });
    expect(verifyResult({ row_counts: {}, seconds: "5" })).toMatchObject({ dump: null, seconds: null, rows: [] });
    // In the dump's order (JSONB orders keys by length), other tables last.
    expect(verifyResult({ row_counts: { jobs: 1, zeta: 2, users: 3, alpha: 4, audit_logs: 5 } })!.rows.map(([t]) => t)).toEqual(["users", "audit_logs", "jobs", "alpha", "zeta"]);
  });

  it("needs backups:restore for restores and test restores", () => {
    expect(needsRestorePermission("verify_logical")).toBe(true);
    expect(needsRestorePermission("restore_pitr")).toBe(true);
    expect(needsRestorePermission("backup_logical")).toBe(false);
    expect(VERIFY_LIMIT_MS).toBe(35 * 24 * 3_600_000);
  });
});
