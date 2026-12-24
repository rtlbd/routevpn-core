import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Check, Minus } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap, type Schemas } from "@/api/client";
import { LangSwitch } from "@/layout/LangSwitch";
import { Logo } from "@/layout/Logo";
import { bytes, money, regionName } from "@/lib/format";
import { TEXT_PAGES } from "@/lib/textpages";

/**
 * The public home page. Same design language as the console (styles.css):
 * paper and ink, hairlines, one signal colour. Every claim on it is
 * something the product does today; prices come from the live catalogue.
 */
export default function Landing() {
  const { t } = useTranslation();
  return (
    <div className="min-h-dvh">
      <a href="#main" className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded focus:bg-surface focus:px-3 focus:py-2">
        {t("landing.skip")}
      </a>
      <Header />
      <main id="main">
        <Hero />
        <Steps />
        <Privacy />
        <Pricing />
        <Resellers />
        <Faq />
      </main>
      <Footer />
    </div>
  );
}

const wrap = "mx-auto w-full max-w-[1120px] px-5 sm:px-8";

function Header() {
  const { t } = useTranslation();
  return (
    <header className="sticky top-0 z-30 border-b border-line bg-bg/90 backdrop-blur-sm supports-[backdrop-filter]:bg-bg/75">
      <div className={`${wrap} flex h-14 items-center gap-6`}>
        <Link to="/" aria-label="RouteVPN">
          <Logo />
        </Link>
        <nav aria-label={t("landing.navLabel")} className="hidden gap-5 text-sm text-ink-2 md:flex">
          <a href="#how" className="hover:text-ink">{t("landing.navHow")}</a>
          <a href="#privacy" className="hover:text-ink">{t("landing.navPrivacy")}</a>
          <a href="#pricing" className="hover:text-ink">{t("landing.navPricing")}</a>
          <a href="#faq" className="hover:text-ink">{t("landing.navFaq")}</a>
        </nav>
        <div className="ml-auto flex items-center gap-1 sm:gap-2">
          <LangSwitch />
          <Link to="/login" className="rounded px-2 py-1.5 text-sm font-medium text-ink-2 hover:text-ink">
            {t("landing.signIn")}
          </Link>
          <Link to="/register" className="hidden h-9 items-center rounded-[var(--radius)] bg-ink px-3.5 text-sm font-medium text-bg hover:bg-ink-2 sm:inline-flex">
            {t("landing.getStarted")}
          </Link>
        </div>
      </div>
    </header>
  );
}

function Hero() {
  const { t } = useTranslation();
  return (
    <section className={`${wrap} grid items-center gap-10 pt-12 pb-16 sm:pt-20 sm:pb-24 lg:grid-cols-[1.05fr_0.95fr] lg:gap-16`}>
      <div>
        <p className="inline-flex items-center gap-2 text-[13px] font-medium text-signal">
          <span className="size-1.5 rounded-full bg-signal" aria-hidden />
          {t("landing.eyebrow")}
        </p>
        <h1 className="mt-4 max-w-[17ch] text-[clamp(2.1rem,5.2vw,3.4rem)] leading-[1.06] font-semibold tracking-[-0.025em] text-balance">
          {t("landing.title")}
        </h1>
        <p className="mt-5 max-w-[52ch] text-[17px] leading-relaxed text-ink-2">{t("landing.lead")}</p>
        <div className="mt-8 flex flex-col gap-3 sm:flex-row">
          <Link to="/register" className="inline-flex h-11 items-center justify-center gap-2 rounded-[var(--radius)] bg-ink px-5 text-[15px] font-medium text-bg hover:bg-ink-2">
            {t("landing.cta")}
            <ArrowRight className="size-4" aria-hidden />
          </Link>
          <a href="#pricing" className="inline-flex h-11 items-center justify-center rounded-[var(--radius)] border border-line-strong bg-surface px-5 text-[15px] font-medium hover:bg-surface-2">
            {t("landing.seePrices")}
          </a>
        </div>
        <p className="mt-4 text-[13px] text-muted">{t("landing.ctaNote")}</p>
      </div>
      <ConfigCard />
    </section>
  );
}

/** A sample AmneziaWG config: what the customer actually gets. */
function ConfigCard() {
  const { t } = useTranslation();
  const k = (s: string) => <span className="text-ink-2">{s}</span>;
  const v = (s: string) => <span className="text-ink">{s}</span>;
  const line = (key: string, val: ReactNode, note?: string) => (
    <div className="flex gap-2 whitespace-pre">
      {k(key.padEnd(10))}
      <span className="text-muted">=</span> {val}
      {note && <span className="ml-auto pl-4 font-sans text-[11.5px] text-signal">{note}</span>}
    </div>
  );
  return (
    <figure className="min-w-0 rounded-[var(--radius-md)] border border-line bg-surface">
      <div className="flex items-center justify-between border-b border-line px-4 py-2.5 text-[12.5px] text-muted">
        <span className="font-mono">phone.conf</span>
        <span>{t("landing.cardSample")}</span>
      </div>
      <pre className="overflow-x-auto px-4 py-4 font-mono text-[12.5px] leading-[1.75] sm:text-[13px]">
        <div className="text-muted">[Interface]</div>
        {line("PrivateKey", <span className="rounded-sm bg-signal-soft px-1 text-signal">{t("landing.cardOnDevice")}</span>)}
        {line("Address", v("10.8.1.2/32"))}
        {line("DNS", v("1.1.1.1, 1.0.0.1"))}
        {line("Jc", v("4"), t("landing.cardJunk"))}
        {line("Jmin", v("40"))}
        {line("Jmax", v("70"))}
        {line("S1", v("57"))}
        {line("S2", v("118"))}
        {line("H1", v("1847203916"), t("landing.cardHeaders"))}
        <div className="h-3" />
        <div className="text-muted">[Peer]</div>
        {line("Endpoint", v("203.0.113.24:51820"))}
        {line("AllowedIPs", v("0.0.0.0/0, ::/0"))}
      </pre>
      <figcaption className="border-t border-line px-4 py-3 text-[13px] leading-snug text-muted">{t("landing.cardCaption")}</figcaption>
    </figure>
  );
}

function Section({ id, eyebrow, title, lead, children }: { id: string; eyebrow: string; title: string; lead?: string; children: ReactNode }) {
  return (
    <section id={id} className="scroll-mt-14 border-t border-line">
      <div className={`${wrap} py-16 sm:py-20`}>
        <div className="grid gap-4 lg:grid-cols-[18rem_1fr] lg:gap-12">
          <div>
            <p className="font-mono text-[12px] tracking-wide text-muted uppercase">{eyebrow}</p>
            <h2 className="mt-2 text-[clamp(1.5rem,3vw,2rem)] leading-tight font-semibold tracking-[-0.02em] text-balance">{title}</h2>
            {lead && <p className="mt-3 text-[15px] text-ink-2">{lead}</p>}
          </div>
          <div className="min-w-0">{children}</div>
        </div>
      </div>
    </section>
  );
}

function Steps() {
  const { t } = useTranslation();
  const steps = [
    { title: t("landing.step1"), body: t("landing.step1Body") },
    { title: t("landing.step2"), body: t("landing.step2Body") },
    { title: t("landing.step3"), body: t("landing.step3Body") },
  ];
  return (
    <Section id="how" eyebrow={t("landing.navHow")} title={t("landing.howTitle")} lead={t("landing.howLead")}>
      <ol className="grid gap-px overflow-hidden rounded-[var(--radius-md)] border border-line bg-line sm:grid-cols-3">
        {steps.map((s, i) => (
          <li key={i} className="bg-surface p-5">
            <span className="num font-mono text-[13px] text-signal">0{i + 1}</span>
            <h3 className="mt-3 font-semibold">{s.title}</h3>
            <p className="mt-1.5 text-[14px] leading-relaxed text-ink-2">{s.body}</p>
          </li>
        ))}
      </ol>
      <p className="mt-5 text-[14px] text-muted">{t("landing.platforms")}</p>
    </Section>
  );
}

function Privacy() {
  const { t } = useTranslation();
  const keep = [t("landing.keep1"), t("landing.keep2"), t("landing.keep3"), t("landing.keep4")];
  const never = [t("landing.never2"), t("landing.never3")];
  return (
    <Section id="privacy" eyebrow={t("landing.navPrivacy")} title={t("landing.privacyTitle")} lead={t("landing.privacyLead")}>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="rounded-[var(--radius-md)] border border-line bg-surface p-5">
          <h3 className="text-[14px] font-semibold">{t("landing.keepTitle")}</h3>
          <ul className="mt-3 flex flex-col gap-2.5">
            {keep.map((x) => (
              <li key={x} className="flex gap-2.5 text-[14px] leading-snug text-ink-2">
                <Minus className="mt-0.5 size-4 shrink-0 text-muted" aria-hidden />
                {x}
              </li>
            ))}
          </ul>
        </div>
        <div className="rounded-[var(--radius-md)] border border-line bg-surface p-5">
          <h3 className="text-[14px] font-semibold">{t("landing.neverTitle")}</h3>
          <ul className="mt-3 flex flex-col gap-2.5">
            {never.map((x) => (
              <li key={x} className="flex gap-2.5 text-[14px] leading-snug text-ink-2">
                <Check className="mt-0.5 size-4 shrink-0 text-signal" aria-hidden />
                {x}
              </li>
            ))}
          </ul>
        </div>
      </div>
    </Section>
  );
}

function Pricing() {
  const { t } = useTranslation();
  const plans = useQuery({ queryKey: ["catalogue"], queryFn: () => unwrap(api.GET("/api/v1/plans")).then((r) => r.data) });
  return (
    <Section id="pricing" eyebrow={t("landing.navPricing")} title={t("landing.pricingTitle")} lead={t("landing.pricingLead")}>
      <div className="overflow-hidden rounded-[var(--radius-md)] border border-line bg-surface">
        {plans.isLoading && <p className="p-5 text-sm text-muted">{t("common.loading")}</p>}
        {plans.isError && <p className="p-5 text-sm text-muted">{t("landing.pricesUnavailable")}</p>}
        {plans.data?.length === 0 && <p className="p-5 text-sm text-muted">{t("plans.none")}</p>}
        <ul className="divide-y divide-line">
          {plans.data?.map((p) => <PlanRow key={p.id} plan={p} />)}
        </ul>
      </div>
      <p className="mt-5 text-[14px] text-muted">{t("landing.payNote")}</p>
    </Section>
  );
}

function PlanRow({ plan }: { plan: Schemas["CataloguePlan"] }) {
  const { t } = useTranslation();
  const price = plan.prices[0];
  const facts = [
    t("plans.days", { count: plan.duration_days }),
    t("plans.devices", { count: plan.device_limit }),
    plan.bandwidth_limit_bytes ? t("plans.data", { size: bytes(plan.bandwidth_limit_bytes) }) : t("plans.unlimitedData"),
    plan.allowed_regions.length ? plan.allowed_regions.map((r) => regionName(r.slice(0, 2))).join(", ") : t("plans.allRegions"),
  ];
  return (
    <li className="grid gap-3 p-5 sm:grid-cols-[1fr_auto] sm:items-center sm:gap-8">
      <div className="min-w-0">
        <h3 className="font-semibold">{plan.name}</h3>
        {plan.description && <p className="mt-0.5 text-[14px] text-muted">{plan.description}</p>}
        <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-[13.5px] text-ink-2">
          {facts.map((f) => (
            <li key={f}>{f}</li>
          ))}
        </ul>
      </div>
      <div className="flex items-center justify-between gap-4 sm:justify-end">
        {price && (
          <p className="num text-[22px] font-semibold tracking-tight">
            {money(price.amount_minor, price.currency)}
            <span className="ml-1 text-[13px] font-normal text-muted">/ {t("plans.days", { count: plan.duration_days })}</span>
          </p>
        )}
        <Link
          to="/register"
          className="inline-flex h-9 shrink-0 items-center rounded-[var(--radius)] border border-line-strong px-3 text-sm font-medium hover:bg-surface-2"
          aria-label={t("landing.choose", { plan: plan.name })}
        >
          {t("landing.chooseShort")}
        </Link>
      </div>
    </li>
  );
}

function Resellers() {
  const { t } = useTranslation();
  return (
    <section className="border-t border-line bg-ink text-bg">
      <div className={`${wrap} grid gap-8 py-14 sm:py-16 md:grid-cols-[1fr_auto] md:items-end`}>
        <div>
          <h2 className="max-w-[24ch] text-[clamp(1.4rem,2.8vw,1.85rem)] leading-tight font-semibold tracking-[-0.02em] text-balance">{t("landing.resellerTitle")}</h2>
          <p className="mt-3 max-w-[60ch] text-[15px] leading-relaxed opacity-75">{t("landing.resellerBody")}</p>
        </div>
        <Link to="/login" className="inline-flex h-11 items-center justify-center gap-2 rounded-[var(--radius)] border border-bg/30 px-5 text-[15px] font-medium hover:bg-bg/10">
          {t("landing.resellerCta")}
          <ArrowRight className="size-4" aria-hidden />
        </Link>
      </div>
    </section>
  );
}

function Faq() {
  const { t } = useTranslation();
  const qs = [1, 2, 3, 4, 5].map((i) => ({ q: t(`landing.q${i}`), a: t(`landing.a${i}`) }));
  return (
    <Section id="faq" eyebrow={t("landing.navFaq")} title={t("landing.faqTitle")}>
      <div className="divide-y divide-line border-y border-line">
        {qs.map((x) => (
          <details key={x.q} className="group">
            <summary className="flex cursor-pointer list-none items-center justify-between gap-4 py-4 font-medium [&::-webkit-details-marker]:hidden">
              {x.q}
              <span className="text-xl leading-none text-muted transition-transform group-open:rotate-45" aria-hidden>
                +
              </span>
            </summary>
            <p className="max-w-[68ch] pb-5 text-[15px] leading-relaxed text-ink-2">{x.a}</p>
          </details>
        ))}
      </div>
    </Section>
  );
}

function Footer() {
  const { t } = useTranslation();
  // Only the pages that are written (ADR-0053).
  const written = useQuery({
    queryKey: ["app-config", "pages"],
    queryFn: () => unwrap(api.GET("/api/v1/app/config", { params: { query: { platform: "android" } } })).then((r) => r.data.pages ?? null),
  }).data;
  return (
    <footer className="border-t border-line">
      <div className={`${wrap} flex flex-col gap-4 py-8 text-sm text-muted sm:flex-row sm:items-center sm:justify-between`}>
        <div className="flex items-center gap-3">
          <Logo className="text-ink" />
          <span>© {new Date().getFullYear()}</span>
        </div>
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
          {TEXT_PAGES.filter((p) => written?.[p]).map((p) => (
            <Link key={p} to={`/${p}`} className="hover:text-ink">{t(`textPages.name.${p}`)}</Link>
          ))}
          <Link to="/login" className="hover:text-ink">{t("landing.signIn")}</Link>
          <Link to="/register" className="hover:text-ink">{t("landing.getStarted")}</Link>
          <LangSwitch />
        </div>
      </div>
    </footer>
  );
}
