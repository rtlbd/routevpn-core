import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { setLang } from "@/i18n";
import { Logo } from "@/layout/Logo";

export function AuthLayout({ title, lead, children, foot }: { title: string; lead?: ReactNode; children: ReactNode; foot?: ReactNode }) {
  const { i18n } = useTranslation();
  const other = i18n.language === "bn" ? "en" : "bn";
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="flex h-14 items-center justify-between px-4 sm:px-6">
        <Logo />
        <button type="button" className="rounded px-2 py-1 text-sm text-muted hover:text-ink" onClick={() => setLang(other)}>
          {other === "bn" ? "বাংলা" : "English"}
        </button>
      </header>
      <main className="flex flex-1 justify-center px-4 pt-[6vh] pb-12 sm:pt-[10vh]">
        <div className="w-full max-w-[400px]">
          <h1 className="text-[22px] font-semibold tracking-tight">{title}</h1>
          {lead && <p className="mt-1.5 text-sm text-muted">{lead}</p>}
          <div className="mt-6">{children}</div>
          {foot && <div className="mt-6 border-t border-line pt-4 text-sm text-muted">{foot}</div>}
        </div>
      </main>
    </div>
  );
}
