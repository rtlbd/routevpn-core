import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import {
  dumpTime,
  draftProblems,
  emptyDraft,
  isAgeIdentity,
  localNow,
  localToUtc,
  needsIdentity,
  restoreBody,
  type DraftProblem,
  type LocalDump,
  type Operation,
  type RestoreDraft,
} from "@/lib/backups";
import { bytes, dateTime, num } from "@/lib/format";
import { Button, cx, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, Select, Textarea, useToast } from "@/ui";
import { KEY, Note, type Destination } from "./shared";

type Step = 1 | 2 | 3;
// Which step asks for each request field, to send a 422 back to it.
const STEP_OF: Record<string, Step> = { method: 1, source: 1, destination_id: 1, dump: 1, target: 1, target_time: 1, age_identity: 2 };

/**
 * Restore the database (ADR-0042) in three steps: what to restore, the key
 * that opens it, and a confirmation with password, authenticator code and
 * the database's name. The password, code and identity live only in this
 * component's state: closing the dialog unmounts it and they are gone.
 */
export function RestoreWizard({
  database,
  dumps,
  destinations,
  initial,
  onClose,
  onStarted,
}: {
  database: string;
  dumps: LocalDump[];
  destinations: Destination[];
  initial: Partial<RestoreDraft>;
  onClose: () => void;
  onStarted: (op: Operation) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [step, setStep] = useState<Step>(1);
  const [draft, setDraft] = useState<RestoreDraft>(() => ({ ...emptyDraft, ...initial }));
  const [identity, setIdentity] = useState("");
  const [reason, setReason] = useState("");
  const [confirm, setConfirm] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [touched, setTouched] = useState(false);

  const problems = draftProblems(draft, dumps);
  const keyNeeded = needsIdentity(draft, dumps);
  const idProblem = identity.trim() ? (isAgeIdentity(identity) ? null : "format") : keyNeeded ? "required" : null;

  const m = useMutation({
    // No variables: the secrets never enter the mutation cache.
    mutationFn: () =>
      unwrap(api.POST("/api/v1/admin/backups/restores", { body: restoreBody(draft, { reason, confirmDatabase: confirm, password, code, identity }) })).then((r) => r.data),
    gcTime: 0,
    onSuccess: (op) => {
      void qc.invalidateQueries({ queryKey: KEY });
      toast(t("backups.restore.queued"));
      onStarted(op);
      onClose();
    },
    onError: (err) => {
      const fields = Object.keys(fieldErrors(err));
      const back = Math.min(...fields.map((f) => STEP_OF[f] ?? 3)) as Step;
      if (fields.length > 0 && back < 3) setStep(back);
      if (err instanceof ApiError && err.code === "invalid_mfa_code") setCode("");
    },
  });
  const set = <K extends keyof RestoreDraft>(k: K, v: RestoreDraft[K]) => {
    setDraft((d) => ({ ...d, [k]: v }));
    m.reset();
  };

  const api422 = fieldErrors(m.error);
  const authErr = m.error instanceof ApiError && m.error.status === 401 ? m.error.code : null;
  const problemText = (p: DraftProblem | undefined) => (p && touched ? t(`backups.restore.problem.${p}`) : undefined);
  const otherError = m.error && Object.keys(api422).length === 0 && authErr !== "invalid_credentials" && authErr !== "invalid_mfa_code";

  const dest = destinations.find((d) => d.id === draft.destinationId);
  const localDump = dumps.find((d) => d.name === draft.dump.trim());
  const pointIso = draft.method === "logical" ? localDump?.modified_at ?? dumpTime(draft.dump) : draft.target === "time" ? localToUtc(draft.when) : null;
  const point =
    draft.method === "logical"
      ? t("backups.restore.pointDump", { name: draft.dump.trim(), when: dateTime(pointIso) })
      : draft.target === "latest"
        ? t("backups.restore.pointLatest")
        : t("backups.restore.pointTime", { when: dateTime(pointIso) });
  const ready = reason.trim() !== "" && confirm === database && password !== "" && /^\d{6}$/.test(code.trim());

  const next = () => {
    setTouched(true);
    const ok = step === 1 ? Object.keys(problems).length === 0 : step === 2 ? !idProblem : false;
    if (!ok) return;
    setStep((step + 1) as Step);
    setTouched(false);
  };

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("backups.restore.title")} description={t("backups.restore.stepOf", { step: num(step), total: num(3) })} wide>
      <ol className="mb-4 grid grid-cols-3 gap-1" aria-label={t("backups.restore.steps")}>
        {([1, 2, 3] as const).map((s) => (
          <li key={s} aria-current={s === step ? "step" : undefined}
            className={cx("border-t-2 pt-1.5 text-[12.5px]", s <= step ? "border-danger text-ink" : "border-line text-muted")}>
            {t(`backups.restore.step${s}`)}
          </li>
        ))}
      </ol>
      <form
        className="flex flex-col gap-4"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          if (step < 3) next();
          else if (ready) m.mutate();
        }}
      >
        {step === 1 && (
          <>
            <Choice
              legend={t("backups.restore.method")}
              value={draft.method}
              onChange={(v) => set("method", v)}
              options={[
                ["logical", t("backups.restore.methodLogical"), t("backups.restore.methodLogicalHint")],
                ["pitr", t("backups.restore.methodPitr"), t("backups.restore.methodPitrHint")],
              ]}
            />
            <Choice
              legend={t("backups.restore.source")}
              value={draft.source}
              onChange={(v) => set("source", v)}
              options={[
                ["local", t("backups.source.local"), t("backups.restore.sourceLocalHint")],
                ["destination", t("backups.source.destination"), destinations.length ? t("backups.restore.sourceDestHint") : t("backups.restore.noDestinations")],
              ]}
              disabled={destinations.length === 0 ? ["destination"] : []}
            />
            {draft.source === "destination" && (
              <Field label={t("backups.op.destination")} error={problemText(problems.destination_id) ?? api422.destination_id}>
                {(p) => (
                  <Select {...p} value={draft.destinationId} onChange={(e) => set("destinationId", e.target.value)}>
                    <option value="">{t("backups.restore.chooseDestination")}</option>
                    {destinations.map((d) => (
                      <option key={d.id} value={d.id}>{d.name} · {d.bucket}/{d.prefix}</option>
                    ))}
                  </Select>
                )}
              </Field>
            )}
            {draft.method === "logical" ? (
              draft.source === "local" ? (
                <Field label={t("backups.op.dump")} error={problemText(problems.dump) ?? api422.dump} hint={dumps.length === 0 ? t("backups.restore.noLocalDumps") : undefined}>
                  {(p) => (
                    <Select {...p} value={draft.dump} onChange={(e) => set("dump", e.target.value)} className="font-mono text-[14px]">
                      <option value="">{t("backups.restore.chooseDump")}</option>
                      {[...dumps].sort((a, b) => b.name.localeCompare(a.name)).map((d) => (
                        <option key={d.name} value={d.name}>
                          {d.name} · {bytes(d.bytes)}{d.encrypted ? ` · ${t("backups.local.encrypted")}` : ""}
                        </option>
                      ))}
                    </Select>
                  )}
                </Field>
              ) : (
                <Field label={t("backups.op.dump")} error={problemText(problems.dump) ?? api422.dump} hint={t("backups.restore.dumpHint")}>
                  {(p) => (
                    <Input {...p} value={draft.dump} onChange={(e) => set("dump", e.target.value)} autoComplete="off" spellCheck={false}
                      placeholder="routevpn-20261216T034500Z" className="font-mono text-[14px]" />
                  )}
                </Field>
              )
            ) : (
              <>
                <Choice
                  legend={t("backups.restore.target")}
                  value={draft.target}
                  onChange={(v) => set("target", v)}
                  options={[
                    ["latest", t("backups.restore.latest"), t("backups.restore.latestHint")],
                    ["time", t("backups.restore.atTime"), t("backups.restore.atTimeHint")],
                  ]}
                />
                {draft.target === "time" && (
                  <Field label={t("backups.restore.when")} error={problemText(problems.target_time) ?? api422.target_time}
                    hint={localToUtc(draft.when) ? t("backups.restore.whenUtc", { utc: localToUtc(draft.when) }) : t("backups.restore.whenHint")}>
                    {(p) => <Input {...p} type="datetime-local" step={1} max={localNow()} value={draft.when} onChange={(e) => set("when", e.target.value)} className="num" />}
                  </Field>
                )}
              </>
            )}
            {(api422.method || api422.source || api422.target) && <ErrorNote error={m.error} reason />}
          </>
        )}

        {step === 2 && (
          <>
            <p className="text-sm text-ink-2">{keyNeeded ? t("backups.restore.keyNeeded") : t("backups.restore.keyOptional")}</p>
            <Field label={t("backups.restore.identity")} error={(touched && idProblem ? t(`backups.restore.identity_${idProblem}`) : undefined) ?? api422.age_identity}
              hint={t("backups.restore.identityHint")}>
              {(p) => (
                <Textarea {...p} value={identity} onChange={(e) => (setIdentity(e.target.value), m.reset())} rows={2} autoComplete="off" autoCorrect="off"
                  autoCapitalize="off" spellCheck={false} data-1p-ignore data-lpignore="true" placeholder="AGE-SECRET-KEY-1…"
                  className="font-mono text-[13px] [-webkit-text-security:disc]" />
              )}
            </Field>
          </>
        )}

        {step === 3 && (
          <>
            <Note tone="danger">
              <p className="font-medium">{t("backups.restore.warnLoss", { point })}</p>
              <p className="mt-1">{t("backups.restore.warnStop")}</p>
            </Note>
            <DefList
              items={[
                [t("backups.restore.method"), draft.method === "logical" ? t("backups.restore.methodLogical") : t("backups.restore.methodPitr")],
                [t("backups.restore.source"), draft.source === "local" ? t("backups.source.local") : dest?.name ?? "—"],
                [t("backups.restore.point"), point],
                [t("backups.restore.identity"), identity.trim() ? t("backups.restore.identityGiven") : t("backups.restore.identityNone")],
              ]}
            />
            <Field label={t("backups.op.reason")} error={api422.reason} hint={t("backups.restore.reasonHint")}>
              {(p) => <Textarea {...p} value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} rows={2} required />}
            </Field>
            <Field label={t("backups.restore.confirmDb", { name: database })} error={api422.confirm_database}>
              {(p) => (
                <Input {...p} value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="off" autoCorrect="off" autoCapitalize="off"
                  spellCheck={false} placeholder={database} className="font-mono" required />
              )}
            </Field>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t("auth.password")} error={authErr === "invalid_credentials" ? t("backups.restore.wrongPassword") : api422.password}>
                {(p) => <Input {...p} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
              </Field>
              <Field label={t("backups.restore.code")} error={authErr === "invalid_mfa_code" ? t("errors.invalid_mfa_code") : api422.code} hint={t("backups.restore.codeHint")}>
                {(p) => (
                  <Input {...p} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))} inputMode="numeric" autoComplete="one-time-code"
                    maxLength={6} pattern="[0-9]{6}" className="num font-mono tracking-[0.2em]" required />
                )}
              </Field>
            </div>
            {otherError && <ErrorNote error={m.error} reason />}
          </>
        )}

        <DialogActions>
          {step === 1 ? (
            <Button onClick={onClose}>{t("common.cancel")}</Button>
          ) : (
            <Button onClick={() => (setStep((s) => (s - 1) as Step), setTouched(false))} disabled={m.isPending}>{t("common.back")}</Button>
          )}
          {step < 3 ? (
            <Button type="submit" variant="primary">{t("common.next")}</Button>
          ) : (
            <Button type="submit" variant="danger" busy={m.isPending} disabled={!ready}>{t("backups.restore.submit")}</Button>
          )}
        </DialogActions>
      </form>
    </Dialog>
  );
}

/** Radio buttons as large rows: easy to hit on a phone. */
function Choice<V extends string>({
  legend,
  value,
  onChange,
  options,
  disabled = [],
}: {
  legend: ReactNode;
  value: V;
  onChange: (v: V) => void;
  options: [V, ReactNode, ReactNode][];
  disabled?: V[];
}) {
  const name = useId();
  return (
    <fieldset className="flex flex-col gap-1.5">
      <legend className="mb-1.5 text-[13px] font-medium text-ink-2">{legend}</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        {options.map(([v, label, hint]) => {
          const off = disabled.includes(v);
          return (
            <label key={v}
              className={cx(
                "flex min-h-11 cursor-pointer gap-2.5 rounded-[var(--radius)] border px-3 py-2.5",
                value === v ? "border-ink bg-surface-2" : "border-line-strong hover:bg-surface-2",
                off && "cursor-not-allowed opacity-50",
              )}>
              <input type="radio" name={name} value={v} className="mt-1 size-4 shrink-0 accent-[var(--ink)]" checked={value === v} disabled={off} onChange={() => onChange(v)} />
              <span className="flex flex-col">
                <span className="text-sm font-medium">{label}</span>
                <span className="text-[13px] text-muted">{hint}</span>
              </span>
            </label>
          );
        })}
      </div>
    </fieldset>
  );
}
