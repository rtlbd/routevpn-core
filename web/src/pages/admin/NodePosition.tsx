import { useTranslation } from "react-i18next";
import { Field, Input } from "@/ui";

type Change = (e: { target: { value: string } }) => void;

/**
 * A node's optional position (ADR-0040): latitude and longitude, given
 * together. Auto placement estimates the distance to customers from it.
 */
export function PositionFields({ latitude, longitude, onLatitude, onLongitude, errors }: {
  latitude: string;
  longitude: string;
  onLatitude: Change;
  onLongitude: Change;
  errors: Record<string, string>;
}) {
  const { t } = useTranslation();
  return (
    <div className="grid grid-cols-2 gap-3 sm:col-span-2">
      <Field label={t("nodes.latitude")} hint={t("nodes.positionHint")} error={errors.latitude}>
        {(p) => <Input {...p} type="number" step="any" min={-90} max={90} value={latitude} onChange={onLatitude} className="font-mono" placeholder="1.3521" />}
      </Field>
      <Field label={t("nodes.longitude")} error={errors.longitude}>
        {(p) => <Input {...p} type="number" step="any" min={-180} max={180} value={longitude} onChange={onLongitude} className="font-mono" placeholder="103.8198" />}
      </Field>
    </div>
  );
}
