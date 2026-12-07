import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import en from "./en";
import bn from "./bn";

export type Lang = "en" | "bn";
const KEY = "routevpn.lang";

function initial(): Lang {
  const saved = localStorage.getItem(KEY);
  if (saved === "en" || saved === "bn") return saved;
  return navigator.language.toLowerCase().startsWith("bn") ? "bn" : "en";
}

export function setLang(l: Lang) {
  localStorage.setItem(KEY, l);
  document.documentElement.lang = l;
  void i18n.changeLanguage(l);
}

const lng = initial();
document.documentElement.lang = lng;

void i18n.use(initReactI18next).init({
  resources: { en: { translation: en }, bn: { translation: bn } },
  lng,
  fallbackLng: "en",
  interpolation: { escapeValue: false },
  returnNull: false,
});

export default i18n;
