import { Power, Tag, X } from "lucide-react";
import { useState, type CSSProperties, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { inLang, isShown, type AppBanner, type AppNotice } from "@/lib/appscreens";
import { cx } from "@/ui";

/*
 * The mobile app's own colours (its colors_routevpn.xml), not the
 * dashboard's: the app is always dark, whatever theme the dashboard has.
 */
const C = {
  background: "#15212f",
  surface: "#1c2b3b",
  border: "#2c3e52",
  text: "#e9eaf0",
  secondary: "#a3aebc",
  hint: "#7f8c9c",
  primary: "#2563eb",
  onPrimary: "#ffffff",
  accent: "#3b82f0",
  noticeSurface: "#3d3219",
  noticeText: "#ffdc94",
  onBanner: "#f2f6f9",
  moon: "#f2c94c",
  style: { offer: "#24503f", news: "#22395f" },
} as const;

const LANGS = ["bn", "en"] as const;
type Lang = (typeof LANGS)[number];

/**
 * A small drawing of the app's screen with what the form holds now, in
 * either language. It follows the app's rules: the other language when a
 * text is empty, nothing for a banner without a title, for a notice without
 * a text or for one that has ended.
 */
export function AppPreview({ screen, notice = null, banner }: { screen: "login" | "home"; notice?: AppNotice | null; banner: AppBanner | null }) {
  const { t, i18n } = useTranslation();
  const [lang, setLang] = useState<Lang>(i18n.language === "bn" ? "bn" : "en");
  const card = banner && isShown(banner) && inLang(banner.title, lang) ? <Banner banner={banner} lang={lang} closable={screen === "home"} /> : null;
  const line = notice && isShown(notice) ? inLang(notice.text, lang) : null;
  return (
    <aside className="w-full max-w-[300px] self-center min-[1120px]:sticky min-[1120px]:top-6 min-[1120px]:w-[260px] min-[1120px]:self-start">
      <div className="mb-2 flex items-center justify-between gap-2 text-[13px] text-muted">
        {t("appScreens.preview")}
        <span role="group" aria-label={t("appScreens.previewLang")} className="flex overflow-hidden rounded-[var(--radius)] border border-line">
          {LANGS.map((l) => (
            <button key={l} type="button" aria-pressed={lang === l} onClick={() => setLang(l)} lang={l}
              className={cx("px-2.5 py-1 text-[12.5px] -outline-offset-2", lang === l ? "bg-ink font-medium text-bg" : "text-muted hover:text-ink")}>
              {l === "bn" ? "বাংলা" : "English"}
            </button>
          ))}
        </span>
      </div>
      <div role="img" aria-label={t(`appScreens.previewOf.${screen}`)} lang={lang}
        className="flex h-[440px] flex-col gap-2.5 overflow-hidden rounded-[24px] px-3 py-4.5 text-[12px] leading-snug"
        style={{ background: C.background, color: C.text }}>
        {screen === "login" ? <LoginScreen lang={lang} notice={line} banner={card} /> : <HomeScreen lang={lang} banner={card} />}
      </div>
    </aside>
  );
}

const box: CSSProperties = { background: C.surface, border: `1px solid ${C.border}` };

function Logo() {
  return <div className="text-center text-[17px] font-semibold">Route<span style={{ color: C.accent }}>VPN</span></div>;
}

function LoginScreen({ lang, notice, banner }: { lang: Lang; notice: string | null; banner: ReactNode }) {
  const t = useTranslation().i18n.getFixedT(lang);
  return (
    <>
      {notice && <div className="rounded-[9px] px-2.5 py-2 text-[11px] break-words" style={{ background: C.noticeSurface, color: C.noticeText }}>{notice}</div>}
      <div className="my-auto flex flex-col gap-2.5">
        <Logo />
        <div className="rounded-[9px] px-3 py-2" style={{ ...box, color: C.hint }}>{t("appScreens.app.identifier")}</div>
        <div className="rounded-[9px] px-3 py-2 text-center font-semibold" style={{ background: C.primary, color: C.onPrimary }}>{t("appScreens.app.logIn")}</div>
      </div>
      {banner}
    </>
  );
}

function HomeScreen({ lang, banner }: { lang: Lang; banner: ReactNode }) {
  const t = useTranslation().i18n.getFixedT(lang);
  return (
    <>
      <Logo />
      <div className="flex flex-col items-center gap-3.5 rounded-[14px] p-3.5 text-[15px] font-semibold" style={box}>
        {t("appScreens.app.notConnected")}
        <span className="grid size-19 place-items-center rounded-full" style={{ background: C.primary, color: C.onPrimary }}><Power size={32} /></span>
      </div>
      <div className="rounded-[14px] px-3 py-2" style={box}>
        {t("appScreens.app.auto")}
        <div className="text-[11px]" style={{ color: C.secondary }}>{t("appScreens.app.autoLine")}</div>
      </div>
      <div className="flex items-baseline justify-between gap-2 rounded-[14px] px-3 py-2" style={box}>
        {t("appScreens.app.plan")}
        <span className="text-[11px]" style={{ color: C.secondary }}>{t("appScreens.app.planLeft")}</span>
      </div>
      {banner}
    </>
  );
}

function Banner({ banner, lang, closable }: { banner: AppBanner; lang: Lang; closable: boolean }) {
  const text = inLang(banner.text, lang);
  return (
    <div className="flex items-center gap-2.5 rounded-[13px] px-3 py-2" style={{ background: C.style[banner.style], color: C.onBanner }}>
      <div className="min-w-0 flex-1 break-words">
        <div className="text-[12.5px] font-semibold">{inLang(banner.title, lang)}</div>
        {text && <div className="text-[11px] opacity-85">{text}</div>}
      </div>
      <Picture banner={banner} />
      {closable && <X size={14} className="shrink-0 opacity-75" />}
    </div>
  );
}

/** The picture the app draws; for a flag, which the dashboard has no pictures of, the country's letters. */
function Picture({ banner }: { banner: AppBanner }) {
  if (banner.icon === "tag") return <Tag size={24} className="shrink-0" />;
  if (banner.icon === "moon") {
    return (
      <svg width="26" height="26" viewBox="0 0 52 52" className="shrink-0">
        <path fill={C.moon} d="M36 38A18 18 0 1 1 30 8a14.5 14.5 0 1 0 6 30z" />
      </svg>
    );
  }
  if (banner.icon === "flag" && banner.country_code?.length === 2) {
    return (
      <span className="grid size-6.5 shrink-0 place-items-center rounded-full text-[11px] font-semibold" style={{ background: C.text, color: C.background }}>
        {banner.country_code}
      </span>
    );
  }
  return null;
}
