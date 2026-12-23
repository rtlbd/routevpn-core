import { useMutation } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import { chars, type AppInfo } from "@/lib/appinfo";
import {
  ICONS,
  loginChanges,
  MAX_BANNER_TEXT_CHARS,
  MAX_BANNER_TITLE_CHARS,
  MAX_NOTICE_CHARS,
  STYLES,
  toLoginBody,
  toLoginForm,
  type AppLoginForm,
} from "@/lib/applogin";
import { isPast } from "@/lib/backups";
import { dateTime, num, regionName } from "@/lib/format";
import { Badge, Button, DefList, Dialog, DialogActions, ErrorNote, Field, fieldErrors, Input, Panel, Select, useToast } from "@/ui";

const isConflict = (err: unknown) => err instanceof ApiError && err.status === 409;

/** The notice and the banner on the app's login screen (ADR-0050). */
export function LoginPanel({ info, onEdit }: { info: AppInfo; onEdit?: () => void }) {
  const { t } = useTranslation();
  const { notice, banner } = info.login;
  return (
    <Panel
      title={t("appLogin.title")}
      className="lg:col-span-2"
      actions={onEdit && <Button size="sm" onClick={onEdit}>{t("appLogin.edit")}</Button>}
    >
      <DefList
        items={[
          [t("appLogin.notice"), notice ? <Shown texts={[notice.text]} url={notice.url} endsAt={notice.ends_at} /> : <None />],
          [t("appLogin.banner"), banner ? (
            <Shown
              texts={[banner.title, banner.text]}
              look={[t(`appLogin.style.${banner.style}`), banner.icon && (banner.icon === "flag" && banner.country_code
                ? t("appLogin.flagOf", { country: regionName(banner.country_code) }) : t(`appLogin.icon.${banner.icon}`))]
                .filter(Boolean).join(", ")}
              url={banner.url}
              endsAt={banner.ends_at}
            />
          ) : <None />],
        ]}
      />
    </Panel>
  );
}

function None() {
  const { t } = useTranslation();
  return <span className="text-muted">{t("appLogin.none")}</span>;
}

type Text = { en: string | null; bn: string | null };

function Shown({ texts, look, url, endsAt }: { texts: Text[]; look?: string; url: string | null; endsAt: string | null }) {
  const { t } = useTranslation();
  const line = (lang: "en" | "bn") => texts.map((x) => x[lang]).filter(Boolean).join(" · ");
  const ended = endsAt !== null && isPast(endsAt);
  return (
    <div className="flex flex-col items-start gap-1">
      {(["en", "bn"] as const).map((l) => line(l) && <span key={l} lang={l}>{line(l)}</span>)}
      {url && <span className="font-mono text-[13px] break-all text-ink-2">{url}</span>}
      <span className="flex flex-wrap items-center gap-2 text-[13px] text-muted">
        {ended ? <Badge>{t("appLogin.ended")}</Badge> : <Badge tone="ok">{t("appLogin.showing")}</Badge>}
        {endsAt && t(ended ? "appLogin.endedAt" : "appLogin.until", { when: dateTime(endsAt) })}
        {look && <span>{look}</span>}
      </span>
    </div>
  );
}

// API field names a 422 may report that the form shows under an input.
const FIELDS = [
  "login.notice.text", "login.notice.text.en", "login.notice.text.bn", "login.notice.url",
  "login.banner.style", "login.banner.icon", "login.banner.country_code", "login.banner.title", "login.banner.title.en", "login.banner.title.bn",
  "login.banner.text.en", "login.banner.text.bn", "login.banner.url",
];

/**
 * Edits only the notice and the banner: the links and texts go back as they
 * were read, and base_generation refuses the save if they changed meanwhile.
 */
export function LoginEditor({ info, reload, onSaved, onClose }: {
  info: AppInfo;
  /** Reads the latest record (after a 409). */
  reload: () => Promise<AppInfo>;
  onSaved: (saved: AppInfo) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const toast = useToast();
  const [base, setBase] = useState(info);
  const [form, setForm] = useState(() => toLoginForm(info.login));
  const fresh = useMutation({
    mutationFn: reload,
    onSuccess: (r) => {
      setBase(r);
      setForm(toLoginForm(r.login));
    },
  });
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/api/v1/admin/app-info", { body: toLoginBody(form, base) })).then((r) => r.data),
    onSuccess: (saved) => {
      onSaved(saved);
      toast(t("appInfo.saved"));
      onClose();
    },
    onError: (err) => {
      if (isConflict(err)) fresh.mutate();
    },
  });
  const conflict = isConflict(save.error);
  const errs = fieldErrors(save.error);
  const busy = fresh.isPending;

  const set = (k: keyof AppLoginForm, v: string) => setForm((f) => ({ ...f, [k]: v }));
  const text = (k: keyof AppLoginForm, label: string, max: number, lang: "en" | "bn", error?: string): ReactNode => (
    <Field label={label} hint={t("appInfo.textHint", { n: num(chars(form[k])), max: num(max) })} error={error}>
      {(p) => <Input {...p} lang={lang} value={form[k]} onChange={(e) => set(k, e.target.value)} disabled={busy} autoComplete="off" />}
    </Field>
  );
  const link = (k: keyof AppLoginForm, error?: string): ReactNode => (
    <Field label={t("appLogin.link")} hint={t("appLogin.linkHint")} error={error}>
      {(p) => (
        <Input {...p} type="url" inputMode="url" placeholder="https://" value={form[k]} onChange={(e) => set(k, e.target.value)} disabled={busy}
          autoComplete="off" spellCheck={false} className="font-mono text-[13px]" />
      )}
    </Field>
  );
  const ends = (k: keyof AppLoginForm): ReactNode => (
    <Field label={t("appLogin.ends")} hint={t("appLogin.endsHint")}>
      {(p) => <Input {...p} type="datetime-local" step={form[k].length > 16 ? 1 : 60} value={form[k]} onChange={(e) => set(k, e.target.value)} disabled={busy} className="num" />}
    </Field>
  );
  const heading = "text-[13px] font-semibold uppercase tracking-[0.06em] text-ink-2";
  const pair = "grid gap-4 sm:grid-cols-2";

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()} title={t("appLogin.editTitle")} description={t("appLogin.editLead")} wide>
      <form
        noValidate
        className="flex flex-col gap-6"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <section aria-labelledby="applogin-notice" className="flex flex-col gap-4">
          <div>
            <h3 id="applogin-notice" className={heading}>{t("appLogin.notice")}</h3>
            <p className="mt-1 text-[13px] text-muted">{t("appLogin.noticeHint")}</p>
          </div>
          <div className={pair}>
            {text("noticeEn", t("appLogin.textEn"), MAX_NOTICE_CHARS, "en", errs["login.notice.text"] ?? errs["login.notice.text.en"])}
            {text("noticeBn", t("appLogin.textBn"), MAX_NOTICE_CHARS, "bn", errs["login.notice.text.bn"])}
            {link("noticeUrl", errs["login.notice.url"])}
            {ends("noticeEnds")}
          </div>
        </section>
        <section aria-labelledby="applogin-banner" className="flex flex-col gap-4">
          <div>
            <h3 id="applogin-banner" className={heading}>{t("appLogin.banner")}</h3>
            <p className="mt-1 text-[13px] text-muted">{t("appLogin.bannerHint")}</p>
          </div>
          <div className={pair}>
            {text("titleEn", t("appLogin.titleEn"), MAX_BANNER_TITLE_CHARS, "en", errs["login.banner.title"] ?? errs["login.banner.title.en"])}
            {text("titleBn", t("appLogin.titleBn"), MAX_BANNER_TITLE_CHARS, "bn", errs["login.banner.title.bn"])}
            {text("textEn", t("appLogin.lineEn"), MAX_BANNER_TEXT_CHARS, "en", errs["login.banner.text.en"])}
            {text("textBn", t("appLogin.lineBn"), MAX_BANNER_TEXT_CHARS, "bn", errs["login.banner.text.bn"])}
            <Field label={t("appLogin.colour")} error={errs["login.banner.style"]}>
              {(p) => (
                <Select {...p} value={form.style} onChange={(e) => set("style", e.target.value)} disabled={busy}>
                  {STYLES.map((s) => <option key={s} value={s}>{t(`appLogin.style.${s}`)}</option>)}
                </Select>
              )}
            </Field>
            <Field label={t("appLogin.picture")} error={errs["login.banner.icon"]}>
              {(p) => (
                <Select {...p} value={form.icon} onChange={(e) => set("icon", e.target.value)} disabled={busy}>
                  <option value="">{t("appLogin.noIcon")}</option>
                  {ICONS.map((i) => <option key={i} value={i}>{t(`appLogin.icon.${i}`)}</option>)}
                </Select>
              )}
            </Field>
            {form.icon === "flag" && (
              <Field label={t("appLogin.country")} hint={t("appLogin.countryHint")} error={errs["login.banner.country_code"]} className="sm:col-span-2">
                {(p) => <Input {...p} value={form.country} onChange={(e) => set("country", e.target.value)} maxLength={2} disabled={busy} autoComplete="off" className="w-24 uppercase" />}
              </Field>
            )}
            {link("bannerUrl", errs["login.banner.url"])}
            {ends("bannerEnds")}
          </div>
        </section>
        <div>
          {conflict && (
            <p role="alert" className="rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
              {fresh.isSuccess ? t("appInfo.conflict") : fresh.isError ? t("appInfo.conflictNoReload") : t("appInfo.conflictLoading")}
            </p>
          )}
          <ErrorNote error={fresh.error} className="mt-3" />
          {!conflict && !FIELDS.some((f) => errs[f]) && <ErrorNote error={save.error} />}
          <DialogActions>
            <Button onClick={onClose}>{t("common.cancel")}</Button>
            <Button type="submit" variant="primary" busy={save.isPending || busy} disabled={!loginChanges(form, base.login)}>
              {t("common.save")}
            </Button>
          </DialogActions>
        </div>
      </form>
    </Dialog>
  );
}
