import { useTranslation } from "react-i18next";
import { ApiError } from "@/api/client";

/**
 * The API's own message when it says more than the translated text: staff
 * screens show it so that an operator sees the cause (for example "node
 * setup is not configured: ..."), not only "the service is busy".
 */
export function apiReason(err: unknown, shown: string): string | undefined {
  if (!(err instanceof ApiError) || err.status === 0) return undefined;
  const m = err.message.trim();
  if (!m || m === shown || /^HTTP \d+$/.test(m)) return undefined;
  return m;
}

/** Translates an API error code; falls back to the API's own message. */
export function useErrorText() {
  const { t, i18n } = useTranslation();
  return (err: unknown): string => {
    if (err instanceof ApiError) {
      // The first try with this Idempotency-Key may still run.
      if (err.code === "conflict" && err.retryAfter !== undefined) return t("errors.service_unavailable");
      const key = `errors.${err.code}`;
      if (i18n.exists(key)) return t(key, { seconds: err.retryAfter ?? 60 });
      return err.message;
    }
    return t("errors.internal_error");
  };
}

/**
 * An error for the user. With `reason`, the API's own message is shown under
 * the translated text (staff screens only: it is English and may name
 * configuration).
 */
export function ErrorNote({ error, className, reason }: { error: unknown; className?: string; reason?: boolean }) {
  const { t } = useTranslation();
  const text = useErrorText();
  if (!error) return null;
  const id = error instanceof ApiError ? error.requestId : undefined;
  const shown = text(error);
  const why = reason ? apiReason(error, shown) : undefined;
  return (
    <div role="alert" className={`rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger ${className ?? ""}`}>
      {shown}
      {why && <span className="mt-1 block text-[12.5px]">{t("errors.reason", { message: why })}</span>}
      {id && <span className="mt-1 block font-mono text-[11.5px] opacity-75">ref {id}</span>}
    </div>
  );
}

/** Field errors from a 422, keyed by field name. */
export function fieldErrors(err: unknown): Record<string, string> {
  if (!(err instanceof ApiError) || err.code !== "validation_failed") return {};
  return Object.fromEntries(err.details.map((d) => [d.field, d.reason]));
}
