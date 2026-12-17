import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { sameSchedule, scheduleBody, scheduleProblems, toScheduleForm, weekdayNames, type ScheduleForm, type Settings } from "@/lib/backups";
import { dateTime, num } from "@/lib/format";
import { Button, ErrorNote, Field, fieldErrors, Input, Panel, Select, useToast } from "@/ui";
import { KEY, Note } from "./shared";

/**
 * When the backup timers run and how long backups are kept. A save names
 * the version it started from (409 when someone saved meanwhile).
 */
export function Schedule({ settings, busy }: { settings: Settings; busy: boolean }) {
  const { t, i18n } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const manage = can("backups:manage");
  // The settings the edit started from.
  const [base, setBase] = useState(settings);
  const [form, setForm] = useState<ScheduleForm>(() => toScheduleForm(settings));
  const dirty = !sameSchedule(form, toScheduleForm(base));
  // A newer version from the server replaces an untouched form.
  useEffect(() => {
    if (settings.version !== base.version && !dirty) {
      setBase(settings);
      setForm(toScheduleForm(settings));
    }
  }, [settings, base.version, dirty]);
  const days = useMemo(() => weekdayNames(i18n.language === "bn" ? "bn-BD" : "en-GB"), [i18n.language]);
  const problems = scheduleProblems(form);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/api/v1/admin/backups/settings", { body: scheduleBody(form, base.version) })).then((r) => r.data),
    onSuccess: (s) => {
      qc.setQueryData(KEY, (o: { settings: Settings } | undefined) => (o ? { ...o, settings: s } : o));
      void qc.invalidateQueries({ queryKey: KEY });
      setBase(s);
      setForm(toScheduleForm(s));
      toast(t("backups.schedule.saved"));
    },
  });
  const conflict = save.error instanceof ApiError && save.error.status === 409;
  const api422 = fieldErrors(save.error);
  const err = (k: keyof ScheduleForm) => {
    const p = problems[k];
    if (p === "time") return t("backups.schedule.badTime");
    if (p === "range") return t("backups.schedule.badRange");
    return api422[k];
  };
  const set = (k: keyof ScheduleForm) => (e: { target: { value: string } }) => setForm((f) => ({ ...f, [k]: e.target.value }));
  const off = !manage || busy;
  const reload = () => {
    setBase(settings);
    setForm(toScheduleForm(settings));
    save.reset();
    void qc.invalidateQueries({ queryKey: KEY });
  };
  const time = (k: "pitr_time" | "prune_time" | "logical_time" | "offsite_time", label: string, hint?: string) => (
    <Field label={label} error={err(k)} hint={hint}>
      {(p) => <Input {...p} type="time" step={60} value={form[k]} onChange={set(k)} disabled={off} required className="num" />}
    </Field>
  );
  const count = (k: "logical_keep_days" | "offsite_wal_minutes" | "pitr_keep_full", label: string, min: number, max: number, hint?: string) => (
    <Field label={label} error={err(k)} hint={hint}>
      {(p) => <Input {...p} type="number" inputMode="numeric" min={min} max={max} step={1} value={form[k]} onChange={set(k)} disabled={off} required className="num" />}
    </Field>
  );
  return (
    <Panel title={t("backups.schedule.title")} className="mt-5">
      <form
        className="flex flex-col gap-5"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          if (Object.keys(problems).length === 0) save.mutate();
        }}
      >
        <p className="text-[13px] text-muted">{t("backups.schedule.timeZone")}</p>
        <fieldset className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <legend className="mb-2 text-[13px] font-semibold text-ink">{t("backups.schedule.base")}</legend>
          <Field label={t("backups.schedule.fullDay")} error={err("full_weekday")} hint={t("backups.schedule.fullDayHint")}>
            {(p) => (
              <Select {...p} value={form.full_weekday} onChange={set("full_weekday")} disabled={off}>
                {days.map((d, i) => <option key={i} value={String(i)}>{d}</option>)}
              </Select>
            )}
          </Field>
          {time("pitr_time", t("backups.schedule.baseTime"))}
          {time("prune_time", t("backups.schedule.pruneTime"))}
          {count("pitr_keep_full", t("backups.schedule.keepFull"), 1, 52, t("backups.schedule.keepFullHint"))}
        </fieldset>
        <fieldset className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <legend className="mb-2 text-[13px] font-semibold text-ink">{t("backups.schedule.logical")}</legend>
          {time("logical_time", t("backups.schedule.logicalTime"))}
          {count("logical_keep_days", t("backups.schedule.keepDays"), 1, 365, t("backups.schedule.keepDaysHint"))}
        </fieldset>
        <fieldset className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <legend className="mb-2 text-[13px] font-semibold text-ink">{t("backups.schedule.offsite")}</legend>
          {time("offsite_time", t("backups.schedule.offsiteTime"))}
          {count("offsite_wal_minutes", t("backups.schedule.walMinutes"), 1, 60, t("backups.schedule.walMinutesHint"))}
        </fieldset>
        {conflict ? (
          <Note tone="danger" role="alert">
            <span className="flex flex-col items-start gap-2">
              {t("backups.schedule.conflict")}
              <Button size="sm" onClick={reload}>{t("backups.schedule.reload")}</Button>
            </span>
          </Note>
        ) : (
          Object.keys(api422).length === 0 && <ErrorNote error={save.error} reason />
        )}
        <div className="flex flex-col-reverse gap-3 sm:flex-row sm:items-center sm:justify-between">
          <p className="text-[13px] text-muted">
            {t("backups.schedule.version", { version: num(base.version), when: dateTime(base.updated_at) })}
          </p>
          {manage && (
            <div className="flex flex-col-reverse gap-2 sm:flex-row">
              {dirty && <Button onClick={reload} disabled={save.isPending}>{t("backups.schedule.undo")}</Button>}
              <Button type="submit" variant="primary" busy={save.isPending} disabled={!dirty || busy || conflict}>
                {t("backups.schedule.save")}
              </Button>
            </div>
          )}
        </div>
        {!manage && <p className="text-[13px] text-muted">{t("backups.schedule.readOnly")}</p>}
      </form>
    </Panel>
  );
}
