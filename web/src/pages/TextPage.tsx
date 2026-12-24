import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import { LangSwitch } from "@/layout/LangSwitch";
import { Logo } from "@/layout/Logo";
import { date } from "@/lib/format";
import { pick, toBlocks, type Section, type TextPageName } from "@/lib/textpages";
import { Button, ErrorNote } from "@/ui";

export const FaqPage = () => <TextPage name="faq" />;
export const PrivacyPage = () => <TextPage name="privacy" />;
export const TermsPage = () => <TextPage name="terms" />;

/**
 * The FAQ, the privacy policy or the terms of service for everyone, with
 * the texts the app shows (ADR-0053). The app stores link here, so the
 * page is only the text: no plans and no prices.
 */
function TextPage({ name }: { name: TextPageName }) {
  const { t } = useTranslation();
  const title = t(`textPages.name.${name}`);
  const q = useQuery({
    queryKey: ["app-page", name],
    queryFn: () => unwrap(api.GET("/api/v1/app/pages/{page}", { params: { path: { page: name } } })).then((r) => r.data),
    retry: (n, err) => n < 2 && !(err instanceof ApiError && err.status === 404),
  });
  useEffect(() => {
    const before = document.title;
    document.title = `${title} · RouteVPN`;
    return () => {
      document.title = before;
    };
  }, [title]);
  const missing = q.error instanceof ApiError && q.error.status === 404;
  return (
    <div className="mx-auto flex min-h-dvh w-full max-w-[720px] flex-col px-5 sm:px-8">
      <header className="flex h-14 items-center justify-between">
        <Link to="/" aria-label="RouteVPN">
          <Logo />
        </Link>
        <LangSwitch />
      </header>
      <main className="pt-6 pb-16 sm:pt-10">
        <h1 className="text-[clamp(1.6rem,5vw,2.1rem)] leading-tight font-semibold tracking-[-0.02em] text-balance">{title}</h1>
        {q.data?.updated_at && <p className="mt-2 text-[13px] text-muted">{t("textPages.updated", { when: date(q.data.updated_at) })}</p>}
        {q.isPending && <p className="mt-6 text-sm text-muted" role="status">{t("common.loading")}</p>}
        {missing && <p className="mt-6 text-[15px] text-ink-2">{t("textPages.missing")}</p>}
        {q.error && !missing && !q.data && (
          <div className="mt-6 flex flex-col items-start gap-3">
            <ErrorNote error={q.error} className="w-full" />
            <Button size="sm" onClick={() => void q.refetch()}>{t("common.retry")}</Button>
          </div>
        )}
        {q.data?.sections.map((s, i) => <SectionText key={i} section={s} />)}
      </main>
    </div>
  );
}

function SectionText({ section }: { section: Section }) {
  const { i18n } = useTranslation();
  const title = pick(section.title, i18n.language);
  const text = pick(section.text, i18n.language);
  return (
    <section className="mt-8 wrap-anywhere">
      <h2 lang={title.lang} className="text-[17px] leading-snug font-semibold">{title.value}</h2>
      <div lang={text.lang} className="mt-2 flex flex-col gap-3 text-[15px] leading-relaxed text-ink-2">
        {toBlocks(text.value).map((b, i) =>
          b.kind === "list" ? (
            <ul key={i} className="list-disc space-y-1 pl-5 marker:text-muted">
              {b.items.map((x, j) => <li key={j}>{x}</li>)}
            </ul>
          ) : (
            <p key={i} className="whitespace-pre-line">{b.text}</p>
          ),
        )}
      </div>
    </section>
  );
}
