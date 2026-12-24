import { useTranslation } from "react-i18next";
import { setLang } from "@/i18n";

/** Switches a public page to the other language, named in that language. */
export function LangSwitch() {
  const { i18n } = useTranslation();
  const other = i18n.language === "bn" ? "en" : "bn";
  return (
    <button type="button" lang={other} className="rounded px-2 py-1 text-sm text-muted hover:text-ink" onClick={() => setLang(other)}>
      {other === "bn" ? "বাংলা" : "English"}
    </button>
  );
}
