import { useTranslation } from "react-i18next";
import { LINK_KEYS, MAX_COMPANY_CHARS, MAX_TAGLINE_CHARS, storedBody, toAbout, toAboutForm, toLinks, toLinksForm } from "@/lib/appinfo";
import { EditorCard, useEditor, type TabProps } from "./editor";
import { LinkField, PAIR, TextField } from "./fields";

const LINK_FIELDS = LINK_KEYS.map((k) => `links.${k}`);
const ABOUT_FIELDS = ["about.tagline.en", "about.tagline.bn", "about.company"];

/** The links that open outside the app; it sends neither `login` nor `home`, so the Core keeps them. */
export function LinksTab(p: TabProps) {
  const { t } = useTranslation();
  const editor = useEditor(p, {
    toForm: (info) => toLinksForm(info.links),
    toBody: (form, base) => ({ ...storedBody(base), links: toLinks(form, base.links) }),
  });
  const { form, set, locked, errors } = editor;
  return (
    <EditorCard editor={editor} fields={LINK_FIELDS}>
      <p className="mb-4 text-sm text-muted">{t("appInfo.linksHint")}</p>
      <div className={PAIR}>
        {LINK_KEYS.map((k) => (
          <LinkField key={k} label={t(`appInfo.link.${k}`)} value={form[k]} onChange={(v) => set({ [k]: v })} locked={locked} error={errors[`links.${k}`]} />
        ))}
      </div>
    </EditorCard>
  );
}

/** The taglines and the company; like the links, without `login` and `home`. */
export function AboutTab(p: TabProps) {
  const { t } = useTranslation();
  const editor = useEditor(p, {
    toForm: (info) => toAboutForm(info.about),
    toBody: (form, base) => ({ ...storedBody(base), about: toAbout(form) }),
  });
  const { form, set, locked, errors } = editor;
  return (
    <EditorCard editor={editor} fields={ABOUT_FIELDS}>
      <p className="mb-4 text-sm text-muted">{t("appInfo.aboutHint")}</p>
      <div className={PAIR}>
        <TextField label={t("appInfo.taglineBn")} lang="bn" max={MAX_TAGLINE_CHARS} value={form.taglineBn} onChange={(v) => set({ taglineBn: v })} locked={locked} error={errors["about.tagline.bn"]} />
        <TextField label={t("appInfo.taglineEn")} lang="en" max={MAX_TAGLINE_CHARS} value={form.taglineEn} onChange={(v) => set({ taglineEn: v })} locked={locked} error={errors["about.tagline.en"]} />
        <TextField label={t("appInfo.company")} max={MAX_COMPANY_CHARS} value={form.company} onChange={(v) => set({ company: v })} locked={locked} error={errors["about.company"]} />
      </div>
    </EditorCard>
  );
}
