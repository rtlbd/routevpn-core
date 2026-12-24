import { Check, Copy as CopyIcon } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { DOCS, DOC_ERRORS, DOC_GROUPS, DOC_LIMITS, LANGS, sample, shortPath, type Doc, type Lang } from "@/lib/apidocs";
import { num } from "@/lib/format";
import type { ApiDocPage } from "@/lib/search";
import { Badge, Button, Copy, Panel, Select, cx } from "@/ui";

const NAV: readonly { id: "begin" | (typeof DOC_GROUPS)[number]["id"] | "trouble"; pages: readonly ApiDocPage[] }[] = [
  { id: "begin", pages: ["start", "safe", "limits"] },
  ...DOC_GROUPS.map((g) => ({ id: g.id, pages: g.docs.map((d) => d.id) })),
  { id: "trouble", pages: ["errors"] },
];
const PRE = "overflow-x-auto font-mono text-[13px] leading-relaxed";
const BOX = "rounded-[var(--radius)] border border-line bg-surface-2";

/** The API guide: a page per request, with samples to copy. `base` is the API's address. */
export function ApiDocs({ base, page, onPage }: { base: string; page: ApiDocPage; onPage: (p: ApiDocPage) => void }) {
  const { t } = useTranslation();
  const [lang, setLang] = useState<Lang>("curl");
  const d = DOCS.find((x) => x.id === page);
  const title = (p: ApiDocPage) => t(`apiDocs.${p}.title`);
  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-4 md:grid-cols-[12rem_minmax(0,1fr)] md:gap-6">
      <Select className="md:hidden" aria-label={t("apiDocs.topic")} value={page} onChange={(e) => onPage(e.target.value as ApiDocPage)}>
        {NAV.map((g) => (
          <optgroup key={g.id} label={t(`apiDocs.group.${g.id}`)}>
            {g.pages.map((p) => <option key={p} value={p}>{title(p)}</option>)}
          </optgroup>
        ))}
      </Select>
      <nav aria-label={t("apiDocs.topic")} className="hidden md:sticky md:top-6 md:block">
        {NAV.map((g) => (
          <div key={g.id} className="mb-4">
            <p className="mb-1 px-2 text-[12.5px] font-medium text-muted">{t(`apiDocs.group.${g.id}`)}</p>
            {g.pages.map((p) => (
              <button
                key={p}
                type="button"
                aria-current={p === page ? "page" : undefined}
                onClick={() => onPage(p)}
                className={cx("block w-full rounded-[var(--radius)] px-2 py-1.5 text-left text-sm", p === page ? "bg-surface-2 font-medium text-ink" : "text-ink-2 hover:bg-surface-2")}
              >
                {title(p)}
              </button>
            ))}
          </div>
        ))}
      </nav>
      <Panel>
        <h2 className="mb-3 text-[17px] font-semibold">{title(page)}</h2>
        {d ? <Endpoint d={d} base={base} lang={lang} setLang={setLang} /> : page === "start" ? <Start base={base} onPage={onPage} /> : page === "safe" ? <Safe /> : page === "limits" ? <Limits /> : <Errors />}
      </Panel>
    </div>
  );
}

const H = ({ children }: { children: ReactNode }) => <h3 className="mb-2 mt-5 text-[13px] font-semibold text-ink-2">{children}</h3>;
const Rows = ({ children }: { children: ReactNode }) => <div className="divide-y divide-line border-y border-line">{children}</div>;
const Row = ({ name, tag, children }: { name: string; tag?: string; children: ReactNode }) => (
  <div className="grid gap-x-4 gap-y-0.5 py-2.5 text-sm sm:grid-cols-[11rem_1fr]">
    <div className="flex items-baseline gap-2">
      <code className="font-mono text-[13px]">{name}</code>
      {tag && <span className="text-[12px] text-muted">{tag}</span>}
    </div>
    <div className="text-ink-2">{children}</div>
  </div>
);
const Note = ({ children }: { children: ReactNode }) => <p className={cx(BOX, "mt-4 px-3 py-2.5 text-sm")}>{children}</p>;

/** Keys with a dot in their name ("batch.id") are stored with an underscore. */
const word = (field: string) => field.replace(".", "_");

function Endpoint({ d, base, lang, setLang }: { d: Doc; base: string; lang: Lang; setLang: (l: Lang) => void }) {
  const { t } = useTranslation();
  return (
    <>
      <p className="text-sm text-ink-2">{t(`apiDocs.${d.id}.lead`)}</p>
      <div className="mt-3 flex flex-wrap items-center gap-x-2 gap-y-1.5">
        <Badge dot={false} tone={d.method === "GET" ? "info" : "ok"}>{d.method}</Badge>
        <code className="min-w-0 break-all font-mono text-[13px]">{shortPath(d)}</code>
      </div>
      <p className="mt-2 text-[13px] text-muted">{t("apiDocs.needs", { scope: t(`apiKeys.scope.${d.scope}`) })}</p>
      {d.body && (
        <>
          <H>{t("apiDocs.send")}</H>
          <Rows>
            {Object.keys(d.body).map((k) => (
              <Row key={k} name={k} tag={d.optional.includes(k) ? t("apiDocs.optional") : undefined}>{t(`apiDocs.${d.id}.body.${k}`)}</Row>
            ))}
          </Rows>
        </>
      )}
      <H>{t("apiDocs.example")}</H>
      <Code key={d.id + lang} text={sample(d, lang, base)}>
        {LANGS.map(([l, n]) => (
          <button key={l} type="button" aria-pressed={l === lang} onClick={() => setLang(l)}
            className={cx("shrink-0 rounded-[var(--radius-sm)] px-1.5 py-1 text-[13px] font-medium sm:px-2", l === lang ? "bg-surface-2 text-ink" : "text-muted hover:text-ink")}>
            {n}
          </button>
        ))}
      </Code>
      <H>{t("apiDocs.answer")}</H>
      <pre className={cx(BOX, PRE, "p-3")} tabIndex={0}>{JSON.stringify({ data: d.answer }, null, 2)}</pre>
      {d.fields.length > 0 && (
        <div className="mt-3">
          <Rows>{d.fields.map((k) => <Row key={k} name={k}>{t(`apiDocs.${d.id}.fields.${word(k)}`)}</Row>)}</Rows>
        </div>
      )}
      {d.note && <Note>{t(`apiDocs.${d.id}.note`)}</Note>}
      {d.idem && <Note>{t("apiDocs.idem")}</Note>}
    </>
  );
}

function Code({ text, children }: { text: string; children: ReactNode }) {
  const { t } = useTranslation();
  const [done, setDone] = useState(false);
  const label = done ? t("apiKeys.copied") : t("common.copy");
  return (
    <div className="overflow-hidden rounded-[var(--radius)] border border-line">
      <div className="flex items-center justify-between gap-2 border-b border-line bg-surface px-2 py-1.5">
        <div className="flex min-w-0 overflow-x-auto sm:gap-0.5">{children}</div>
        <Button size="sm" variant="ghost" className="shrink-0" aria-label={label} onClick={() => void navigator.clipboard.writeText(text).then(() => setDone(true))}>
          {done ? <Check size={14} /> : <CopyIcon size={14} />}
          <span className="hidden sm:inline">{label}</span>
        </Button>
      </div>
      <pre className={cx(PRE, "bg-surface-2 p-3")} tabIndex={0} data-testid="api-sample">{text}</pre>
    </div>
  );
}

function Start({ base, onPage }: { base: string; onPage: (p: ApiDocPage) => void }) {
  const { t } = useTranslation();
  const steps: { id: "key" | "plan" | "card"; page?: ApiDocPage }[] = [{ id: "key" }, { id: "plan", page: "plans" }, { id: "card", page: "make" }];
  return (
    <>
      <ol className="divide-y divide-line">
        {steps.map((s, i) => (
          <li key={s.id} className="flex gap-3 py-3">
            <span className="num flex size-6 shrink-0 items-center justify-center rounded-full border border-line-strong text-[13px]" aria-hidden>{num(i + 1)}</span>
            <span className="min-w-0 text-sm">
              <span className="font-medium">{t(`apiDocs.start.step.${s.id}`)}</span>
              <span className="mt-0.5 block text-ink-2">
                {t(`apiDocs.start.how.${s.id}`)}
                {s.page && (
                  <>
                    {" "}
                    <button type="button" className="underline decoration-line-strong underline-offset-2 hover:text-ink" onClick={() => onPage(s.page!)}>{t(`apiDocs.${s.page}.title`)}</button>
                  </>
                )}
              </span>
            </span>
          </li>
        ))}
      </ol>
      <H>{t("apiDocs.start.address")}</H>
      <Copy value={base} />
      <H>{t("apiDocs.start.header")}</H>
      <Copy value="Authorization: Bearer rvk_..." />
    </>
  );
}

function Safe() {
  const { t } = useTranslation();
  return (
    <ul className="flex list-disc flex-col gap-2 pl-5 text-sm">
      {(["server", "each", "limit", "leaked"] as const).map((k) => <li key={k}>{t(`apiDocs.safe.${k}`)}</li>)}
    </ul>
  );
}

function Limits() {
  const { t } = useTranslation();
  return (
    <>
      <div className="divide-y divide-line border-y border-line">
        {DOC_LIMITS.map(([id, n]) => (
          <div key={id} className="grid gap-x-4 gap-y-0.5 py-2.5 text-sm sm:grid-cols-[1fr_1fr]">
            <span className="text-ink-2">{t(`apiDocs.limits.what.${id}`)}</span>
            <span className="num font-medium">{t(`apiDocs.limits.most.${id}`, { n: num(n) })}</span>
          </div>
        ))}
      </div>
      <Note>{t("apiDocs.limits.note")}</Note>
    </>
  );
}

function Errors() {
  const { t } = useTranslation();
  return (
    <>
      <pre className={cx(BOX, PRE, "p-3")} tabIndex={0}>{JSON.stringify({ error: { code: "insufficient_balance", message: "...", request_id: "286a0563..." } }, null, 2)}</pre>
      <div className="mt-4">
        <Rows>
          {DOC_ERRORS.map(([status, code]) => (
            <div key={code} className="grid gap-x-4 gap-y-0.5 py-2.5 text-sm sm:grid-cols-[15rem_1fr]">
              <span className="flex items-baseline gap-2">
                <span className="font-mono text-[13px] font-medium">{status}</span>
                <code className="font-mono text-[13px]">{code}</code>
              </span>
              <span className="text-ink-2">{t(`apiDocs.errors.${code}`)}</span>
            </div>
          ))}
        </Rows>
      </div>
      <p className="mt-4 text-sm text-ink-2">{t("apiDocs.errors.support")}</p>
    </>
  );
}
