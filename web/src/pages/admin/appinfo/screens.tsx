import { useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { storedBody } from "@/lib/appinfo";
import {
  ICONS,
  isShown,
  MAX_BANNER_TEXT_CHARS,
  MAX_BANNER_TITLE_CHARS,
  MAX_NOTICE_CHARS,
  STYLES,
  toBanner,
  toBannerForm,
  toNotice,
  toNoticeForm,
  type BannerForm,
  type NoticeForm,
} from "@/lib/appscreens";
import { dateTime, regionName } from "@/lib/format";
import { Badge, Field, Input, Select } from "@/ui";
import { EditorCard, useEditor, type TabProps } from "./editor";
import { EndField, LinkField, PAIR, TextField } from "./fields";
import { AppPreview } from "./preview";

// The API's field names, as a 422 reports them.
const under = (at: string, names: string[]) => names.map((n) => `${at}.${n}`);
const NOTICE_FIELDS = ["text", "text.en", "text.bn", "url", "ends_at"];
const BANNER_FIELDS = ["style", "icon", "country_code", "title", "title.en", "title.bn", "text.en", "text.bn", "url", "ends_at"];
const LOGIN_FIELDS = [...under("login.notice", NOTICE_FIELDS), ...under("login.banner", BANNER_FIELDS)];
const HOME_FIELDS = under("home.banner", BANNER_FIELDS);

/** The login screen's notice and banner (ADR-0050); `home` is left out, so the Core keeps it. */
export function LoginTab(p: TabProps) {
  const editor = useEditor(p, {
    toForm: ({ login }) => ({ notice: toNoticeForm(login.notice), banner: toBannerForm(login.banner) }),
    toBody: (form, base) => ({ ...storedBody(base), login: { notice: toNotice(form.notice), banner: toBanner(form.banner) } }),
  });
  const { form, set, stored } = editor;
  return (
    <EditorCard editor={editor} fields={LOGIN_FIELDS}>
      <WithPreview preview={<AppPreview screen="login" notice={toNotice(form.notice)} banner={toBanner(form.banner)} />}>
        <NoticeSection {...editor} at="login.notice" form={form.notice} stored={stored.login.notice} onChange={(notice) => set({ notice })} />
        <hr className="border-line" />
        <BannerSection {...editor} at="login.banner" form={form.banner} stored={stored.login.banner} onChange={(banner) => set({ banner })} />
      </WithPreview>
    </EditorCard>
  );
}

/** The banner of the app's VPN screen (ADR-0051); `login` is left out, so the Core keeps it. */
export function HomeTab(p: TabProps) {
  const editor = useEditor(p, {
    toForm: ({ home }) => ({ banner: toBannerForm(home.banner) }),
    toBody: (form, base) => ({ ...storedBody(base), home: { banner: toBanner(form.banner) } }),
  });
  const { form, set, stored } = editor;
  return (
    <EditorCard editor={editor} fields={HOME_FIELDS}>
      <WithPreview preview={<AppPreview screen="home" banner={toBanner(form.banner)} />}>
        <BannerSection {...editor} at="home.banner" form={form.banner} stored={stored.home.banner} onChange={(banner) => set({ banner })} />
      </WithPreview>
    </EditorCard>
  );
}

/** The preview beside the fields where two columns of them still fit, else below. */
function WithPreview({ preview, children }: { preview: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-8 min-[1120px]:flex-row">
      <div className="flex min-w-0 flex-1 flex-col gap-6">{children}</div>
      {preview}
    </div>
  );
}

interface SectionProps<F> {
  /** Where the part is in the API's record: the start of its error fields. */
  at: string;
  form: F;
  /** What the app has now. */
  stored: { ends_at: string | null } | null;
  onChange: (f: F) => void;
  locked: boolean;
  write: boolean;
  errors: Record<string, string>;
}

function NoticeSection({ at, form, stored, onChange, locked, write, errors }: SectionProps<NoticeForm>) {
  const { t } = useTranslation();
  const set = (patch: Partial<NoticeForm>) => onChange({ ...form, ...patch });
  const err = (name: string) => errors[`${at}.${name}`];
  return (
    <Section title={t("appScreens.notice")} stored={stored} empty={toNotice(form) === null} onRemove={write ? () => onChange(toNoticeForm(null)) : undefined} locked={locked}>
      <TextField label={t("appScreens.textBn")} lang="bn" max={MAX_NOTICE_CHARS} value={form.textBn} onChange={(textBn) => set({ textBn })} locked={locked} error={err("text") ?? err("text.bn")} />
      <TextField label={t("appScreens.textEn")} lang="en" max={MAX_NOTICE_CHARS} value={form.textEn} onChange={(textEn) => set({ textEn })} locked={locked} error={err("text.en")} />
      <LinkField label={t("appScreens.link")} value={form.url} onChange={(url) => set({ url })} locked={locked} error={err("url")} />
      <EndField value={form.ends} onChange={(ends) => set({ ends })} locked={locked} error={err("ends_at")} />
    </Section>
  );
}

function BannerSection({ at, form, stored, onChange, locked, write, errors }: SectionProps<BannerForm>) {
  const { t } = useTranslation();
  const set = (patch: Partial<BannerForm>) => onChange({ ...form, ...patch });
  const err = (name: string) => errors[`${at}.${name}`];
  const country = form.country.trim();
  return (
    <Section title={t("appScreens.banner")} stored={stored} empty={toBanner(form) === null} onRemove={write ? () => onChange(toBannerForm(null)) : undefined} locked={locked}>
      <TextField label={t("appScreens.titleBn")} lang="bn" max={MAX_BANNER_TITLE_CHARS} value={form.titleBn} onChange={(titleBn) => set({ titleBn })} locked={locked} error={err("title") ?? err("title.bn")} />
      <TextField label={t("appScreens.titleEn")} lang="en" max={MAX_BANNER_TITLE_CHARS} value={form.titleEn} onChange={(titleEn) => set({ titleEn })} locked={locked} error={err("title.en")} />
      <TextField label={t("appScreens.lineBn")} lang="bn" max={MAX_BANNER_TEXT_CHARS} value={form.textBn} onChange={(textBn) => set({ textBn })} locked={locked} error={err("text.bn")} />
      <TextField label={t("appScreens.lineEn")} lang="en" max={MAX_BANNER_TEXT_CHARS} value={form.textEn} onChange={(textEn) => set({ textEn })} locked={locked} error={err("text.en")} />
      <Field label={t("appScreens.colour")} error={err("style")}>
        {(p) => (
          <Select {...p} value={form.style} onChange={(e) => set({ style: e.target.value as BannerForm["style"] })} disabled={locked}>
            {STYLES.map((s) => <option key={s} value={s}>{t(`appScreens.style.${s}`)}</option>)}
          </Select>
        )}
      </Field>
      <Field label={t("appScreens.picture")} error={err("icon")}>
        {(p) => (
          <Select {...p} value={form.icon} onChange={(e) => set({ icon: e.target.value as BannerForm["icon"] })} disabled={locked}>
            <option value="">{t("appScreens.noIcon")}</option>
            {ICONS.map((i) => <option key={i} value={i}>{t(`appScreens.icon.${i}`)}</option>)}
          </Select>
        )}
      </Field>
      {form.icon === "flag" && (
        <Field label={t("appScreens.country")} hint={/^[a-z]{2}$/i.test(country) ? regionName(country) : t("appScreens.countryHint")} error={err("country_code")} className="sm:col-start-2">
          {(p) => (
            <Input {...p} value={form.country} onChange={(e) => set({ country: e.target.value })} maxLength={2} readOnly={locked} autoComplete="off" spellCheck={false}
              className="uppercase read-only:bg-surface-2 read-only:text-ink-2" />
          )}
        </Field>
      )}
      <LinkField label={t("appScreens.link")} value={form.url} onChange={(url) => set({ url })} locked={locked} error={err("url")} />
      <EndField value={form.ends} onChange={(ends) => set({ ends })} locked={locked} error={err("ends_at")} />
    </Section>
  );
}

/** A part's heading: whether the app shows it now and until when, and Remove, which empties the fields. */
function Section({ title, stored, empty, onRemove, locked, children }: {
  title: string;
  stored: { ends_at: string | null } | null;
  /** The form holds nothing: saving it removes the part. */
  empty: boolean;
  onRemove?: () => void;
  locked: boolean;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  // New fields after Remove: a half-typed end time is "" for React, which would leave it standing.
  const [removals, setRemovals] = useState(0);
  const heading = useRef<HTMLHeadingElement>(null);
  const shown = isShown(stored);
  return (
    <section>
      <div className="mb-4 flex items-start justify-between gap-3">
        <div className="flex min-h-6 min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
          {/* Takes the focus from Remove, which goes away when pressed. */}
          <h2 ref={heading} tabIndex={-1} className="text-[15px] font-semibold focus:outline-none">{title}</h2>
          <span role="status" className="contents">
            {stored && empty && <span className="text-[13px] text-warn">{t("appScreens.removed")}</span>}
            {stored && !empty && (shown ? <Badge tone="ok">{t("appScreens.showing")}</Badge> : <Badge>{t("appScreens.ended")}</Badge>)}
            {stored?.ends_at && !empty && (
              <span className="text-[13px] text-muted">{t(shown ? "appScreens.until" : "appScreens.endedAt", { when: dateTime(stored.ends_at) })}</span>
            )}
          </span>
        </div>
        {onRemove && !empty && (
          <button
            type="button"
            disabled={locked}
            onClick={() => {
              onRemove();
              setRemovals((n) => n + 1);
              heading.current?.focus();
            }}
            className="-my-2 shrink-0 py-2.5 text-[13px] text-muted underline hover:text-ink"
          >
            {t("appScreens.remove")} <span className="sr-only">{title}</span>
          </button>
        )}
      </div>
      <div key={removals} className={PAIR}>{children}</div>
    </section>
  );
}
