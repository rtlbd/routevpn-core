import { ShieldCheck } from "lucide-react";
import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";
import { hasSecondFactor, useAuth } from "@/auth/session";
import { Button } from "@/ui";

// The dialogs (and the QR code library) load only when asked for.
const TwoFactorWizard = lazy(() => import("@/pages/app/account/TwoFactorWizard").then((m) => ({ default: m.TwoFactorWizard })));
const AddPasskey = lazy(() => import("@/pages/app/account/Passkeys").then((m) => ({ default: m.AddPasskey })));

/**
 * Accounts that chose "Later" in this tab. Memory only (never storage): a
 * reload, or signing in again, offers it again.
 */
const later = new Set<string>();

/**
 * The optional two-factor offer of the reseller area (ADR-0046), above
 * every page while the session has no second factor.
 */
export function TwoFactorBanner() {
  const { t } = useTranslation();
  const { profile } = useAuth();
  const id = profile?.id ?? "";
  const [hidden, setHidden] = useState(() => later.has(id));
  const [dialog, setDialog] = useState<null | "totp" | "passkey">(null);
  const dismiss = () => {
    later.add(id);
    setHidden(true);
  };
  const show = !!profile && !hasSecondFactor(profile) && !hidden && !later.has(id);

  return (
    <>
      {show && (
        <section aria-labelledby="two-factor-offer" className="mb-5 flex flex-col gap-3 rounded-[var(--radius-md)] border border-line bg-surface p-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-3">
            <ShieldCheck className="mt-0.5 size-5 shrink-0 text-ink-2" aria-hidden />
            <div>
              <h2 id="two-factor-offer" className="text-[14.5px] font-medium">
                {t("mfaOffer.title")} <span className="font-normal text-muted">{t("mfaOffer.optional")}</span>
              </h2>
              <p className="max-w-prose text-[13.5px] text-ink-2">{t("mfaOffer.body")}</p>
            </div>
          </div>
          <div className="flex shrink-0 gap-2">
            <Button className="flex-1 sm:flex-none" onClick={dismiss}>
              {t("mfaOffer.later")}
            </Button>
            <Button variant="primary" className="flex-[2] sm:flex-none" onClick={() => setDialog("totp")}>
              {t("mfaOffer.turnOn")}
            </Button>
          </div>
        </section>
      )}
      <Suspense fallback={null}>
        {dialog === "totp" && <TwoFactorWizard onClose={() => setDialog(null)} onPasskey={() => setDialog("passkey")} />}
        {/* A passkey protects the next sign-ins made with it; this password session stays as it is, so the offer is put away for now. */}
        {dialog === "passkey" && profile && <AddPasskey profile={profile} onClose={() => setDialog(null)} onAdded={dismiss} />}
      </Suspense>
    </>
  );
}
