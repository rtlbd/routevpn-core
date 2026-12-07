import { useTranslation } from "react-i18next";
import { ApiError } from "@/api/client";

/** Translates an API error code; falls back to the API's own message. */
export function useErrorText() {
  const { t, i18n } = useTranslation();
  return (err: unknown): string => {
    if (err instanceof ApiError) {
      const key = `errors.${err.code}`;
      if (i18n.exists(key)) return t(key, { seconds: err.retryAfter ?? 60 });
      return err.message;
    }
    return t("errors.internal_error");
  };
}

export function ErrorNote({ error, className }: { error: unknown; className?: string }) {
  const text = useErrorText();
  if (!error) return null;
  const id = error instanceof ApiError ? error.requestId : undefined;
  return (
    <div role="alert" className={`rounded-[var(--radius)] border border-danger/30 bg-danger-soft px-3 py-2.5 text-sm text-danger ${className ?? ""}`}>
      {text(error)}
      {id && <span className="mt-1 block font-mono text-[11.5px] opacity-75">ref {id}</span>}
    </div>
  );
}

/** Field errors from a 422, keyed by field name. */
export function fieldErrors(err: unknown): Record<string, string> {
  if (!(err instanceof ApiError) || err.code !== "validation_failed") return {};
  return Object.fromEntries(err.details.map((d) => [d.field, d.reason]));
}
