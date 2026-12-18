import { Link } from "@tanstack/react-router";
import { Activity, Bell, Cpu, CreditCard, DatabaseBackup, FileClock, Gauge, Globe, Info, KeyRound, LayoutGrid, Network, Package, ReceiptText, Server, ShieldCheck, SlidersHorizontal, Smartphone, Store, Tags, Ticket, UserRound, Users, Wallet } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useAuth } from "@/auth/session";
import { Button, Empty } from "@/ui";
import { Shell, type NavItem } from "./Shell";

export function AppArea() {
  const { t } = useTranslation();
  const nav: NavItem[] = [
    { to: "/app", label: t("nav.overview"), icon: Gauge, tab: true, exact: true },
    { to: "/app/devices", label: t("nav.devices"), icon: Smartphone, tab: true },
    { to: "/app/servers", label: t("nav.servers"), icon: Globe, tab: true },
    { to: "/app/plans", label: t("nav.plans"), icon: Package },
    { to: "/app/billing", label: t("nav.billing"), icon: ReceiptText, tab: true },
    { to: "/app/notifications", label: t("nav.notifications"), icon: Bell },
    { to: "/app/account", label: t("nav.account"), icon: UserRound, tab: true },
  ];
  return <Shell area="app" nav={nav} />;
}

/**
 * Two-factor authentication as the API's RequireMFA sees it: an
 * authenticator app on the account, or a session started with a passkey
 * (ADR-0043).
 */
function hasSecondFactor(p: { mfa_enabled: boolean; passkey_session: boolean } | undefined): boolean {
  return !!p && (p.mfa_enabled || p.passkey_session);
}

/** Areas that need two-factor authentication show how to enable it first. */
function NeedsMfa() {
  const { t } = useTranslation();
  return (
    <div className="mx-auto mt-[12vh] max-w-md rounded-[var(--radius-md)] border border-line bg-surface">
      <Empty
        title={t("gate.mfaTitle")}
        action={
          <Link to="/app/account">
            <Button variant="primary">{t("gate.mfaAction")}</Button>
          </Link>
        }
      >
        {t("gate.mfaBody")} {t("gate.mfaPasskey")}
      </Empty>
    </div>
  );
}

function NoAccess() {
  const { t } = useTranslation();
  return (
    <div className="mx-auto mt-[12vh] max-w-md rounded-[var(--radius-md)] border border-line bg-surface">
      <Empty
        title={t("gate.noAccess")}
        action={
          <Link to="/app">
            <Button>{t("gate.toApp")}</Button>
          </Link>
        }
      />
    </div>
  );
}

export function ResellerArea() {
  const { t } = useTranslation();
  const { isReseller, profile } = useAuth();
  if (!isReseller) return <NoAccess />;
  if (!hasSecondFactor(profile)) return <NeedsMfa />;
  const nav: NavItem[] = [
    { to: "/reseller", label: t("nav.wallet"), icon: Wallet, tab: true, exact: true },
    { to: "/reseller/customers", label: t("nav.customers"), icon: Users, tab: true },
    { to: "/reseller/cards", label: t("nav.cardManager"), icon: Ticket, tab: true },
  ];
  return <Shell area="reseller" nav={nav} />;
}

export function AdminArea() {
  const { t } = useTranslation();
  const { isStaff, can, profile } = useAuth();
  if (!isStaff) return <NoAccess />;
  if (!hasSecondFactor(profile)) return <NeedsMfa />;
  const all: (NavItem & { perm?: string })[] = [
    { to: "/admin", label: t("nav.overview"), icon: LayoutGrid, exact: true },
    { to: "/admin/users", label: t("nav.users"), icon: Users, perm: "users:read" },
    { to: "/admin/subscriptions", label: t("nav.subscriptions"), icon: FileClock, perm: "subscriptions:read" },
    { to: "/admin/plans", label: t("nav.plans"), icon: Package, perm: "plans:read" },
    { to: "/admin/pricing", label: t("nav.pricing"), icon: Tags, perm: "plans:read" },
    { to: "/admin/nodes", label: t("nav.nodes"), icon: Server, perm: "nodes:read" },
    { to: "/admin/vpn-settings", label: t("nav.vpnSettings"), icon: SlidersHorizontal, perm: "nodes:read" },
    { to: "/admin/peers", label: t("nav.peers"), icon: Network, perm: "peers:read" },
    { to: "/admin/sessions", label: t("nav.sessions"), icon: Activity, perm: "peers:read" },
    { to: "/admin/payments", label: t("nav.payments"), icon: CreditCard, perm: "payments:read" },
    { to: "/admin/cards", label: t("nav.cardManager"), icon: Ticket, perm: "cards:read" },
    { to: "/admin/resellers", label: t("nav.resellers"), icon: Store, perm: "resellers:read" },
    { to: "/admin/app-info", label: t("nav.appInfo"), icon: Info, perm: "app:read" },
    { to: "/admin/backups", label: t("nav.backups"), icon: DatabaseBackup, perm: "backups:read" },
    { to: "/admin/system", label: t("nav.system"), icon: Cpu, perm: "system:read" },
    { to: "/admin/roles", label: t("nav.roles"), icon: KeyRound, perm: "roles:read" },
    { to: "/admin/audit", label: t("nav.audit"), icon: ShieldCheck, perm: "audit:read" },
  ];
  const nav = all.filter((n) => !n.perm || can(n.perm));
  return <Shell area="admin" nav={nav} />;
}
