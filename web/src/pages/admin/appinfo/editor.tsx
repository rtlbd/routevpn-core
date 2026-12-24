import { queryOptions, useMutation, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useBlocker } from "@tanstack/react-router";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, unwrap } from "@/api/client";
import type { AppInfo, AppInfoBody } from "@/lib/appinfo";
import { dateTime } from "@/lib/format";
import { Button, Dialog, DialogActions, ErrorNote, fieldErrors, useToast } from "@/ui";

export const appInfoQuery = queryOptions({
  queryKey: ["admin", "app-info"],
  queryFn: () => unwrap(api.GET("/api/v1/admin/app-info")).then((r) => r.data),
});

/** The editor once its record is there; until then that it loads, or why it cannot. */
export function Loaded({ query, children }: { query: UseQueryResult<unknown>; children: ReactNode }) {
  const { t } = useTranslation();
  const { data, error } = query;
  if (data !== undefined) return children;
  if (!error) return <p className="text-sm text-muted" role="status">{t("common.loading")}</p>;
  return (
    <div className="flex flex-col items-start gap-2">
      <ErrorNote error={error} className="w-full" />
      {/* 403 and other client errors do not change on a second try. */}
      {!(error instanceof ApiError && error.status >= 400 && error.status < 500) && (
        <Button size="sm" onClick={() => void query.refetch()}>{t("common.retry")}</Button>
      )}
    </div>
  );
}

const isConflict = (err: unknown) => err instanceof ApiError && err.status === 409;

export interface TabProps {
  info: AppInfo;
  write: boolean;
}

/** How a tab turns the record into its form and the form into the PUT body. Both must be pure. */
interface Part<F, R = AppInfo, B = AppInfoBody> {
  toForm: (record: R) => F;
  toBody: (form: F, base: R) => B;
}

/** Where a record comes from and goes to. */
interface Store<R, B> {
  /** Reads it again, into the query cache. */
  reload: () => Promise<unknown>;
  send: (body: B) => Promise<R>;
  /** Puts a saved record into the query cache. */
  keep: (saved: R) => Promise<void>;
}

/** The state of a tab that edits its part of the app info record. */
export function useEditor<F>({ info, write }: TabProps, part: Part<F>) {
  const qc = useQueryClient();
  return useRecordEditor({ record: info, write }, part, {
    reload: () => qc.fetchQuery({ ...appInfoQuery, staleTime: 0 }),
    send: (body) => unwrap(api.PUT("/api/v1/admin/app-info", { body })).then((r) => r.data),
    keep: async (saved) => {
      // A refetch on its way may have read the record before this save.
      await qc.cancelQueries({ queryKey: appInfoQuery.queryKey });
      qc.setQueryData(appInfoQuery.queryKey, saved);
    },
  });
}

/**
 * The state of one form. Until something is edited the form follows the
 * record; from the first edit on it keeps the record it started from, whose
 * generation the save names, so two administrators cannot overwrite each
 * other unnoticed. After a 409 the edit starts again from the newer record.
 */
export function useRecordEditor<F, R extends { updated_at: string | null }, B>(
  { record, write }: { record: R; write: boolean },
  { toForm, toBody }: Part<F, R, B>,
  store: Store<R, B>,
) {
  const { t } = useTranslation();
  const toast = useToast();
  const [edit, setEdit] = useState<{ base: R; form: F } | null>(null);
  const base = edit?.base ?? record;
  const form = edit?.form ?? toForm(record);
  const reload = useMutation({ mutationFn: store.reload, onSuccess: () => setEdit(null) });
  const save = useMutation({
    mutationFn: () => store.send(toBody(form, base)),
    onSuccess: async (saved) => {
      await store.keep(saved);
      setEdit(null);
      toast(t("appInfo.saved"));
    },
    onError: (err) => {
      if (isConflict(err)) reload.mutate();
    },
  });
  const busy = save.isPending || reload.isPending;
  return {
    form,
    set: (patch: Partial<F>) => setEdit((e) => ({ base: e?.base ?? record, form: { ...(e?.form ?? toForm(record)), ...patch } })),
    /** The record as the app has it now. */
    stored: record,
    write,
    /** Nothing may be typed: no permission, or a save is on its way. */
    locked: !write || busy,
    busy,
    // Both through toBody, so that spaces, key order and time notation do not count.
    dirty: edit !== null && JSON.stringify(toBody(form, base)) !== JSON.stringify(toBody(toForm(base), base)),
    errors: fieldErrors(save.error),
    save,
    reload,
  };
}

type Editor = Pick<ReturnType<typeof useEditor<unknown>>, "write" | "busy" | "dirty" | "errors" | "reload"> & {
  stored: { updated_at: string | null };
  save: { error: Error | null; mutate: () => void };
};

// Signing out (or a session that ended) must not wait for an answer here:
// the page is gone by then.
const mayAsk = ({ next }: { next: { pathname: string } }) => next.pathname !== "/login";

/**
 * Whether every end time is complete. The browser hands over a half-typed one
 * as "", which would be saved as "no end"; `checkValidity` tells them apart
 * and makes the field say so (EndField).
 */
function endsComplete(form: HTMLFormElement): boolean {
  const bad = [...form.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')].filter((i) => !i.checkValidity());
  bad[0]?.focus();
  return bad.length === 0;
}

/**
 * The card around a tab's form: problems, the "last changed" line and Save.
 * `fields` are the API's names of the fields the form shows errors under.
 */
export function EditorCard({ editor, fields, children }: { editor: Editor; fields: readonly string[]; children: ReactNode }) {
  const { t } = useTranslation();
  const { save, reload, stored, dirty, busy, write, errors } = editor;
  const conflict = isConflict(save.error);
  const failed = save.error && !conflict;
  const named = Object.keys(errors);
  const underFields = named.length > 0 && named.every((f) => fields.includes(f));
  const blocker = useBlocker({ shouldBlockFn: mayAsk, disabled: !dirty, enableBeforeUnload: true, withResolver: true });
  return (
    <>
      <form
        noValidate
        className="rounded-[var(--radius-md)] border border-line bg-surface"
        onSubmit={(e) => {
          e.preventDefault();
          if (dirty && !busy && endsComplete(e.currentTarget)) save.mutate();
        }}
      >
        <div className="p-4 sm:p-5">{children}</div>
        {(conflict || (failed && !underFields)) && (
          <div className="flex flex-col items-start gap-3 px-4 pb-4 sm:px-5 sm:pb-5">
            {conflict && (
              <p role="alert" className="w-full rounded-[var(--radius)] border border-warn/30 bg-warn-soft px-3 py-2.5 text-sm text-warn">
                {reload.isSuccess ? t("appInfo.conflict") : reload.isError ? t("appInfo.conflictNoReload") : t("appInfo.conflictLoading")}
              </p>
            )}
            {conflict && reload.isError && <Button size="sm" onClick={() => reload.mutate()}>{t("common.retry")}</Button>}
            {failed && !underFields && <ErrorNote error={save.error} className="w-full" reason />}
          </div>
        )}
        <footer className="flex min-h-14 items-center justify-between gap-3 border-t border-line px-4 py-2.5 sm:px-5">
          <span className="text-[13px] text-muted">
            {stored.updated_at ? t("appInfo.changed", { when: dateTime(stored.updated_at) }) : t("appInfo.neverChanged")}
          </span>
          {write && <Button type="submit" variant="primary" busy={busy} disabled={!dirty}>{t("appInfo.save")}</Button>}
        </footer>
      </form>
      <Dialog open={blocker.status === "blocked"} onOpenChange={(o) => !o && blocker.reset?.()} title={t("appInfo.unsaved")} description={t("appInfo.unsavedBody")}>
        <DialogActions>
          <Button onClick={() => blocker.reset?.()}>{t("appInfo.keepEditing")}</Button>
          <Button variant="danger" onClick={() => blocker.proceed?.()}>{t("appInfo.discard")}</Button>
        </DialogActions>
      </Dialog>
    </>
  );
}
