import { useMutation, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { RequestKey, isRepeated, unknownOutcome } from "@/lib/wallet";
import { Button, Dialog, DialogActions, ErrorNote, Field, Input, Textarea, useToast } from "@/ui";

/**
 * A button that opens a confirmation dialog, optionally asking for a reason
 * (the API records it in the audit log), and runs `action`.
 */
export function ActionButton({
  label,
  title,
  body,
  reason,
  reasonRequired = true,
  confirm,
  variant = "secondary",
  action,
  invalidate,
  done,
  size,
  children,
  onDone,
}: {
  label: ReactNode;
  title: ReactNode;
  body?: ReactNode;
  /** Ask for a reason. */
  reason?: boolean;
  reasonRequired?: boolean;
  confirm?: ReactNode;
  variant?: "secondary" | "danger" | "primary" | "ghost";
  /** `key.send` makes an action that must not happen twice safe to try again. */
  action: (reason: string, key: RequestKey) => Promise<unknown>;
  invalidate: QueryKey[];
  done?: string;
  size?: "sm" | "md";
  /** Extra fields rendered above the reason. */
  children?: ReactNode;
  /** Called after a successful action (for example to leave a deleted item's page). */
  onDone?: () => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [why, setWhy] = useState("");
  const [key] = useState(() => new RequestKey());
  const refresh = () => invalidate.forEach((k) => void qc.invalidateQueries({ queryKey: k }));
  const m = useMutation({
    mutationFn: () => action(why.trim(), key),
    onSuccess: (r) => {
      refresh();
      toast(isRepeated(r) ? t("errors.already_done") : (done ?? t("common.saved")));
      setOpen(false);
      setWhy("");
      onDone?.();
    },
    onError: (e) => unknownOutcome(e) && refresh(),
  });
  // After a lost answer the form is sent again as it was: a changed one
  // would be another request, and could charge a second time.
  const locked = key.unsure && (m.isPending || m.isError);
  const close = () => {
    setOpen(false);
    m.reset();
    key.closed();
  };
  return (
    <>
      <Button variant={variant === "primary" ? "primary" : variant} size={size} onClick={() => setOpen(true)}>
        {label}
      </Button>
      <Dialog open={open} onOpenChange={(o) => !o && close()} title={title}>
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            if (!m.isPending) m.mutate();
          }}
        >
          {body && <div className="text-sm text-ink-2">{body}</div>}
          <fieldset disabled={locked} className="flex min-w-0 flex-col gap-4 empty:hidden">
            {children}
            {reason && (
              <Field label={t("admin.reason")} hint={t("admin.reasonHint")}>
                {(p) => <Textarea {...p} value={why} onChange={(e) => setWhy(e.target.value)} maxLength={500} required={reasonRequired} rows={2} />}
              </Field>
            )}
          </fieldset>
          {key.unsure && !locked && (
            <p role="alert" className="text-sm text-warn">
              {t("adminWallet.unsure")}
            </p>
          )}
          <ErrorNote error={m.error} />
          <DialogActions>
            <Button onClick={close}>{t("common.cancel")}</Button>
            <Button type="submit" variant={variant === "danger" ? "danger" : "primary"} busy={m.isPending}>
              {confirm ?? label}
            </Button>
          </DialogActions>
        </form>
      </Dialog>
    </>
  );
}

/** A labelled numeric input used inside ActionButton dialogs. */
export function NumberField({ label, value, onChange, hint, min, step }: { label: string; value: string; onChange: (v: string) => void; hint?: string; min?: number; step?: string }) {
  return (
    <Field label={label} hint={hint}>
      {(p) => <Input {...p} type="number" inputMode="decimal" min={min} step={step} value={value} onChange={(e) => onChange(e.target.value)} required />}
    </Field>
  );
}

/** Filter bar above a list: wraps on phones. */
export function Filters({ children }: { children: ReactNode }) {
  return <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">{children}</div>;
}
