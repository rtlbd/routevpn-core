import { queryOptions, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ExternalLink, GripVertical, Plus, Trash2 } from "lucide-react";
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import {
  addSection, isTooLong, MAX_SECTION_TEXT_CHARS, MAX_SECTION_TITLE_CHARS, MAX_SECTIONS, moveSection, TEXT_PAGES, toPageBody, toPageForm,
  type SectionForm, type TextPage, type TextPageName,
} from "@/lib/textpages";
import { Button, cx } from "@/ui";
import { EditorCard, Loaded, useRecordEditor } from "./editor";
import { PAIR, TextField } from "./fields";

export const textPagesQuery = queryOptions({
  queryKey: ["admin", "app-pages"],
  queryFn: () => unwrap(api.GET("/api/v1/admin/app-pages")).then((r) => r.data),
});

/** The API's names of a section's fields; an error for either language comes without `.en` or `.bn`. */
const FIELDS = ["title", "title.en", "title.bn", "text", "text.en", "text.bn"] as const;

/**
 * The FAQ, privacy policy and terms of service (ADR-0053), one page at a
 * time; each is saved on its own.
 */
export function PagesTab({ write, page, onPage }: { write: boolean; page: TextPageName; onPage: (p: TextPageName) => void }) {
  const { t } = useTranslation();
  const q = useQuery(textPagesQuery);
  const record = q.data?.find((p) => p.page === page);
  return (
    <>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div role="group" aria-label={t("textPages.choose")} className="flex flex-wrap gap-2">
          {TEXT_PAGES.map((name) => (
            <button
              key={name}
              type="button"
              aria-pressed={name === page}
              onClick={() => name !== page && onPage(name)}
              className={cx("min-h-9 rounded-full border px-4 text-[14px]", name === page ? "border-ink bg-ink font-medium text-bg" : "border-line-strong text-ink-2 hover:text-ink")}
            >
              {t(`textPages.name.${name}`)}
            </button>
          ))}
        </div>
        {record && record.sections.length > 0 && (
          <a href={`/${page}`} target="_blank" rel="noreferrer" className="ml-auto inline-flex min-h-9 items-center gap-1.5 text-[13px] text-ink-2 underline underline-offset-4 hover:text-ink">
            {t("textPages.open")}
            <ExternalLink className="size-3.5" aria-hidden />
          </a>
        )}
      </div>
      <Loaded query={q}>{record && <PageEditor key={page} record={record} write={write} />}</Loaded>
    </>
  );
}

function PageEditor({ record, write }: { record: TextPage; write: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const editor = useRecordEditor({ record, write }, { toForm: toPageForm, toBody: toPageBody }, {
    reload: () => qc.fetchQuery({ ...textPagesQuery, staleTime: 0 }),
    send: (body) => unwrap(api.PUT("/api/v1/admin/app-pages/{page}", { params: { path: { page: record.page } }, body })).then((r) => r.data),
    keep: async (saved) => {
      // A refetch on its way may have read the page before this save.
      await qc.cancelQueries({ queryKey: textPagesQuery.queryKey });
      qc.setQueryData(textPagesQuery.queryKey, (all) => all?.map((p) => (p.page === saved.page ? saved : p)));
    },
  });
  const { form: { sections }, set, locked, errors, save } = editor;
  const [open, setOpen] = useState<number | null>(null);
  const [said, setSaid] = useState("");
  const list = useRef<HTMLUListElement>(null);
  const focus = useRef<string | null>(null);

  // Open the first section the Core refused, so that its message is seen: once per answer.
  useEffect(() => {
    const at = /^sections\.(\d+)\./.exec(Object.keys(errors)[0] ?? "")?.[1];
    if (at !== undefined) setOpen(Number(at));
  }, [save.error]);

  // A moved or added section is a new element at its place: focus follows it.
  useEffect(() => {
    if (focus.current) list.current?.querySelector<HTMLElement>(focus.current)?.focus();
    focus.current = null;
  });

  const change = (next: SectionForm[]) => {
    // The Core's messages name positions, which are now other sections.
    if (save.error) save.reset();
    set({ sections: next });
  };
  const patch = (at: number, p: Partial<SectionForm>) => set({ sections: sections.map((s, i) => (i === at ? { ...s, ...p } : s)) });
  const title = (s: SectionForm) => s.titleBn.trim() || s.titleEn.trim() || t("textPages.untitled");
  const move = (from: number, to: number) => {
    if (to < 0 || to >= sections.length || to === from) return;
    const next = moveSection(sections, from, to);
    change(next);
    if (open !== null) setOpen(next.indexOf(sections[open]!));
    focus.current = `[data-at="${to}"] [data-grip]`;
    setSaid(t("textPages.moved", { title: title(sections[from]!), at: to + 1, of: sections.length }));
  };
  const drag = useRowDrag(list, move);
  const words = record.page === "faq" ? "faq" : "section";

  return (
    <EditorCard editor={editor} fields={sections.flatMap((_, i) => FIELDS.map((f) => `sections.${i}.${f}`))}>
      {sections.length === 0 ? (
        <p className="text-sm text-muted">{t("textPages.empty")}</p>
      ) : (
        <ul ref={list} className="rounded-[var(--radius)] border border-line">
          {sections.map((s, i) => {
            const err = (f: string) => errors[`sections.${i}.${f}`];
            const bad = isTooLong(s) || FIELDS.some(err);
            return (
              <li key={s.key} data-at={i} className={cx("relative border-line not-first:border-t", drag.from === i && "opacity-50")}>
                {drag.line === i && <span className="absolute inset-x-0 -top-0.5 z-10 h-0.5 bg-signal" aria-hidden />}
                {drag.line === sections.length && i === sections.length - 1 && <span className="absolute inset-x-0 -bottom-0.5 z-10 h-0.5 bg-signal" aria-hidden />}
                <div className="flex min-h-12 items-center">
                  {write && (
                    <button
                      type="button"
                      data-grip
                      disabled={locked}
                      aria-label={t("textPages.move", { title: title(s) })}
                      title={t("textPages.moveHint")}
                      className="flex size-11 shrink-0 cursor-grab touch-none items-center justify-center text-muted hover:text-ink active:cursor-grabbing disabled:cursor-default"
                      onKeyDown={(e: KeyboardEvent) => {
                        const by = { ArrowUp: -1, ArrowDown: 1 }[e.key];
                        if (!by) return;
                        e.preventDefault();
                        move(i, i + by);
                      }}
                      {...drag.grip(i)}
                    >
                      <GripVertical className="size-4" aria-hidden />
                    </button>
                  )}
                  <button
                    type="button"
                    aria-expanded={open === i}
                    onClick={() => setOpen(open === i ? null : i)}
                    className={cx("flex min-h-12 min-w-0 flex-1 items-center gap-3 py-2 pr-3 text-left text-[14px] -outline-offset-2", !write && "pl-3", open === i && "font-medium")}
                  >
                    <span className={cx("min-w-0 flex-1", open === i ? "wrap-anywhere" : "truncate")}>{title(s)}</span>
                    {bad && <span className="shrink-0 text-[13px] font-normal text-danger">{t("textPages.problem")}</span>}
                    <ChevronDown className={cx("size-4 shrink-0 text-muted", open === i && "rotate-180")} aria-hidden />
                  </button>
                </div>
                {open === i && (
                  <div className="border-t border-line bg-bg/50 p-3 sm:p-4">
                    <div className={PAIR}>
                      <TextField locked={locked} label={t(`textPages.${words}.titleBn`)} lang="bn" max={MAX_SECTION_TITLE_CHARS} value={s.titleBn} onChange={(v) => patch(i, { titleBn: v })} error={err("title.bn") ?? err("title")} />
                      <TextField locked={locked} label={t(`textPages.${words}.titleEn`)} lang="en" max={MAX_SECTION_TITLE_CHARS} value={s.titleEn} onChange={(v) => patch(i, { titleEn: v })} error={err("title.en")} />
                      <TextField locked={locked} label={t(`textPages.${words}.textBn`)} lang="bn" rows={5} max={MAX_SECTION_TEXT_CHARS} value={s.textBn} onChange={(v) => patch(i, { textBn: v })} error={err("text.bn") ?? err("text")} />
                      <TextField locked={locked} label={t(`textPages.${words}.textEn`)} lang="en" rows={5} max={MAX_SECTION_TEXT_CHARS} value={s.textEn} onChange={(v) => patch(i, { textEn: v })} error={err("text.en")} />
                    </div>
                    {write && (
                      <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
                        <span className="text-[13px] text-muted">{t("textPages.hint")}</span>
                        <Button
                          size="sm"
                          disabled={locked}
                          onClick={() => {
                            change(sections.filter((x) => x !== s));
                            setOpen(null);
                          }}
                        >
                          <Trash2 className="size-4" aria-hidden />
                          {t("textPages.remove")}
                        </Button>
                      </div>
                    )}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {write && sections.length < MAX_SECTIONS && (
        <Button
          size="sm"
          className="mt-3"
          disabled={locked}
          onClick={() => {
            change(addSection(sections));
            setOpen(sections.length);
            focus.current = `[data-at="${sections.length}"] input`;
          }}
        >
          <Plus className="size-4" aria-hidden />
          {t(`textPages.${words}.add`)}
        </Button>
      )}
      <p role="status" className="sr-only">{said}</p>
    </EditorCard>
  );
}

/** How close to the window's edge a drag scrolls the page. */
const EDGE = 96;

/**
 * Dragging a row by its grip, with a mouse, a pen or a finger. The rows stay
 * where they are until the drop; a line shows where it would go.
 */
function useRowDrag(list: React.RefObject<HTMLUListElement | null>, onMove: (from: number, to: number) => void) {
  // `line` is the gap the row would go into: before row `line`.
  const [drag, setDrag] = useState<{ from: number; line: number | null } | null>(null);
  const gapAt = (y: number) => {
    const rows = [...(list.current?.children ?? [])].map((r) => r.getBoundingClientRect());
    const at = rows.findIndex((r) => y < r.top + r.height / 2);
    return at < 0 ? rows.length : at;
  };
  // The gaps on both sides of the row leave it where it is.
  const lineAt = (from: number, y: number) => {
    const gap = gapAt(y);
    return gap === from || gap === from + 1 ? null : gap;
  };
  const grip = (from: number) => ({
    onPointerDown: (e: PointerEvent<HTMLButtonElement>) => {
      if (e.button !== 0) return;
      e.currentTarget.setPointerCapture(e.pointerId);
      setDrag({ from, line: null });
    },
    onPointerMove: (e: PointerEvent) => {
      if (drag?.from !== from) return;
      if (e.clientY < EDGE) window.scrollBy(0, -12);
      else if (e.clientY > window.innerHeight - EDGE) window.scrollBy(0, 12);
      setDrag({ from, line: lineAt(from, e.clientY) });
    },
    onPointerUp: (e: PointerEvent) => {
      if (drag?.from !== from) return;
      const line = lineAt(from, e.clientY);
      setDrag(null);
      if (line !== null) onMove(from, line > from ? line - 1 : line);
    },
    onPointerCancel: () => setDrag(null),
  });
  return { from: drag?.from, line: drag?.line, grip };
}
