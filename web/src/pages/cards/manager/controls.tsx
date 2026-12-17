import { Search } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Badge, Input, Select, type Tone } from "@/ui";
import type { BatchStatus, CardStatus } from "./shared";

const cardTone: Record<CardStatus, Tone> = { not_active: "neutral", active: "ok", expired: "warn", pending: "warn", suspended: "danger", removed: "neutral" };
const batchTone: Record<BatchStatus, Tone> = { pending: "warn", active: "ok", suspended: "danger", removed: "neutral" };

export function CardBadge({ status }: { status: CardStatus }) {
  const { t } = useTranslation();
  return <Badge tone={cardTone[status]}>{t(`cards.status.${status}`)}</Badge>;
}

export function BatchBadge({ status }: { status: BatchStatus }) {
  const { t } = useTranslation();
  return <Badge tone={batchTone[status]}>{t(`cards.batchStatus.${status}`)}</Badge>;
}

export function SearchBox({ value, onChange, placeholder, label }: { value: string; onChange: (v: string) => void; placeholder: string; label: string }) {
  return (
    <label className="relative flex min-w-0 flex-1 basis-full items-center sm:basis-auto sm:max-w-xs">
      <span className="sr-only">{label}</span>
      <Search className="pointer-events-none absolute left-2.5 size-4 text-muted" aria-hidden />
      <Input value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} className="pl-8" type="search" />
    </label>
  );
}

export function FilterSelect({ label, value, onChange, children }: { label: string; value: string; onChange: (v: string) => void; children: ReactNode }) {
  return (
    <label className="flex min-w-0 items-center gap-2 text-sm">
      <span className="shrink-0 text-muted">{label}</span>
      <Select value={value} onChange={(e) => onChange(e.target.value)} className="min-w-0" aria-label={label}>
        {children}
      </Select>
    </label>
  );
}
