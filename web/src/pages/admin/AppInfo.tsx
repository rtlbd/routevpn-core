import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ChangeEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import {
  changes,
  chars,
  isHttpsLink,
  LINK_KEYS,
  MAX_COMPANY_CHARS,
  MAX_TAGLINE_CHARS,
  toBody,
  toForm,
  type AppInfo,
  type AppInfoBody,
  type AppInfoForm,
  type LinkKey,
} from "@/lib/appinfo";
import { dateTime, num, shortId } from "@/lib/format";
import { Button, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, PageHeader, Panel, useToast } from "@/ui";
import { LoginEditor, LoginPanel } from "./AppLogin";

const key = ["admin", "app-info"] as const;
const load = () => unwrap(api.GET("/api/v1/admin/app-info")).then((r) => r.data);
const isConflict = (err: unknown) => err instanceof ApiError && err.status === 409;

// API field names, as a 422 reports them.
const FIELDS = [...LINK_KEYS.map((k) => `links.${k}`), "about.tagline.en", "about.tagline.bn", "about.company"];

/**
 * The links and texts the mobile apps show (ADR-0038), served publicly by
 * GET /api/v1/app/config. Anyone with app:read sees them; app:write may
 * change them. A save names the generation it started from, so two
 * administrators cannot overwrite each other unnoticed (409). The notice
 * and banner of the login screen have their own dialog (AppLogin.tsx); this
 * one does not send them, so the Core keeps them.
 */
export default function AppInfoPage() {
  const { t } = useTranslation();
  const { can } = useAuth();
  const qc = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [editingLogin, setEditingLogin] = useState(false);
  const q = useQuery({ queryKey: key, queryFn: load });
  const info = q.data;
  const write = can("app:write");
  return (
    <>
      <PageHeader
        title={t("appInfo.title")}
        description={t("appInfo.lead")}
        actions={info && write && (
          <Button variant="primary" onClick={() => setEditing(true)}>{t("appInfo.edit")}</Button>
        )}
      />
      <p className="rounded-[var(--radius)] border border-line bg-surface-2 px-3 py-2.5 text-sm text-ink-2">{t("appInfo.public")}</p>
      {q.isLoading && <p className="mt-4 text-sm text-muted" role="status">{t("common.loading")}</p>}
      {q.error && (
        <div className="mt-4 flex flex-col items-start gap-2">
          <ErrorNote error={q.error} className="w-full" />
          {/* 403 and other client errors do not change on a second try. */}
          {!(q.error instanceof ApiError && q.error.status >= 400 && q.error.status < 500) && (
            <Button size="sm" onClick={() => void q.refetch()}>{t("common.retry")}</Button>
          )}
        </div>
      )}
      {info && (
        <>
          {!write && <p className="mt-4 text-[13px] text-muted">{t("appInfo.readOnly")}</p>}
          <div className="mt-5 grid gap-5 lg:grid-cols-2">
            <Panel title={t("appInfo.links")}>
              <DefList items={LINK_KEYS.map((k): [string, ReactNode] => [t(`appInfo.link.${k}`), <LinkValue value={info.links[k]} />])} />
            </Panel>
            <Panel title={t("appInfo.about")}>
              <DefList
                items={[
                  [t("appInfo.taglineEn"), <TextValue value={info.about.tagline.en} lang="en" />],
                  [t("appInfo.taglineBn"), <TextValue value={info.about.tagline.bn} lang="bn" />],
                  [t("appInfo.company"), <TextValue value={info.about.company} />],
                ]}
              />
            </Panel>
            <LoginPanel info={info} onEdit={write ? () => setEditingLogin(true) : undefined} />
          </div>
          <p className="mt-3 text-[13px] text-muted">
            {!info.updated_at
              ? t("appInfo.neverChanged", { generation: num(info.generation) })
              : info.updated_by
                ? t("appInfo.changedBy", { generation: num(info.generation), when: dateTime(info.updated_at), who: shortId(info.updated_by) })
                : t("appInfo.changed", { generation: num(info.generation), when: dateTime(info.updated_at) })}
          </p>
        </>
      )}
      {editing && info && <Editor info={info} onClose={() => setEditing(false)} />}
      {editingLogin && info && (
        <LoginEditor
          info={info}
          reload={() => qc.fetchQuery({ queryKey: key, queryFn: load, staleTime: 0 })}
          onSaved={(saved) => qc.setQueryData(key, saved)}
          onClose={() => setEditingLogin(false)}
        />
      )}
    </>
  );
}

function NotSet() {
  const { t } = useTranslation();
  return <span className="text-muted">{t("appInfo.notSet")}</span>;
}

function LinkValue({ value }: { value: string | null }) {
  if (!value) return <NotSet />;
  if (!isHttpsLink(value)) return <span className="font-mono text-[13px] break-all">{value}</span>;
  return (
    <a href={value} target="_blank" rel="noopener noreferrer" className="font-mono text-[13px] break-all hover:underline">
      {value}
    </a>
  );
}

function TextValue({ value, lang }: { value: string | null; lang?: string }) {
  if (!value) return <NotSet />;
  return <span lang={lang}>{value}</span>;
}

function Editor({ info, onClose }: { info: AppInfo; onClose: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  // The values the edit started from; a save sends their generation.
  const [base, setBase] = useState(info);
  const [form, setForm] = useState<AppInfoForm>(() => toForm(info));
  // After a 409 the newer values replace the form: the edit starts again
  // from what the other administrator saved.
  const reload = useMutation({
    mutationFn: () => qc.fetchQuery({ queryKey: key, queryFn: load, staleTime: 0 }),
    onSuccess: (fresh) => {
      setBase(fresh);
      setForm(toForm(fresh));
    },
  });
  const save = useMutation({
    mutationFn: (body: AppInfoBody) => unwrap(api.PUT("/api/v1/admin/app-info", { body })).then((r) => r.data),
    onSuccess: (saved) => {
      qc.setQueryData(key, saved);
      toast(t("appInfo.saved"));
      onClose();
    },
    onError: (err) => {
      if (isConflict(err)) reload.mutate();
    },
  });
  const conflict = isConflict(save.error);
  const errs = fieldErrors(save.error);
  const onField = FIELDS.some((f) => errs[f]);
  const busy = reload.isPending;
  const setLink = (k: LinkKey, v: string) => setForm((f) => ({ ...f, links: { ...f.links, [k]: v } }));
  const set = (k: "taglineEn" | "taglineBn" | "company") => (e: ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [k]: e.target.value }));
  const textHint = (v: string, max: number) => t("appInfo.textHint", { n: num(chars(v)), max: num(max) });
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("appInfo.editTitle")} description={t("appInfo.editLead")} wide>
      <form
        noValidate
        className="flex flex-col gap-6"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate(toBody(form, base.generation));
        }}
      >
        <section aria-labelledby="appinfo-links" className="flex flex-col gap-4">
          <div>
            <h3 id="appinfo-links" className="text-[13px] font-semibold uppercase tracking-[0.06em] text-ink-2">{t("appInfo.links")}</h3>
            <p className="mt-1 text-[13px] text-muted">{t("appInfo.linksHint")}</p>
          </div>
          {LINK_KEYS.map((k) => (
            <Field key={k} label={t(`appInfo.link.${k}`)} error={errs[`links.${k}`]}>
              {(p) => (
                <Input {...p} type="url" inputMode="url" value={form.links[k]} onChange={(e) => setLink(k, e.target.value)} disabled={busy}
                  placeholder="https://" autoComplete="off" spellCheck={false} className="font-mono text-[13px]" />
              )}
            </Field>
          ))}
        </section>
        <section aria-labelledby="appinfo-about" className="flex flex-col gap-4">
          <h3 id="appinfo-about" className="text-[13px] font-semibold uppercase tracking-[0.06em] text-ink-2">{t("appInfo.about")}</h3>
          <Field label={t("appInfo.taglineEn")} hint={textHint(form.taglineEn, MAX_TAGLINE_CHARS)} error={errs["about.tagline.en"]}>
            {(p) => <Input {...p} lang="en" value={form.taglineEn} onChange={set("taglineEn")} disabled={busy} autoComplete="off" />}
          </Field>
          <Field label={t("appInfo.taglineBn")} hint={textHint(form.taglineBn, MAX_TAGLINE_CHARS)} error={errs["about.tagline.bn"]}>
            {(p) => <Input {...p} lang="bn" value={form.taglineBn} onChange={set("taglineBn")} disabled={busy} autoComplete="off" />}
          </Field>
          <Field label={t("appInfo.company")} hint={textHint(form.company, MAX_COMPANY_CHARS)} error={errs["about.company"]}>
            {(p) => <Input {...p} value={form.company} onChange={set("company")} disabled={busy} autoComplete="off" />}
          </Field>
        </section>
        <div>
          {conflict && (
            <p role="alert" className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
              {reload.isSuccess ? t("appInfo.conflict") : reload.isError ? t("appInfo.conflictNoReload") : t("appInfo.conflictLoading")}
            </p>
          )}
          <ErrorNote error={reload.error} className="mt-3" />
          {!conflict && !onField && <ErrorNote error={save.error} />}
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={save.isPending || busy} disabled={!changes(form, base)}>
              {t("common.save")}
            </Button>
          </DialogActions>
        </div>
      </form>
    </Dialog>
  );
}
