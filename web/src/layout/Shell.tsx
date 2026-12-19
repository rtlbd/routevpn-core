import * as D from "@radix-ui/react-dialog";
import * as Menu from "@radix-ui/react-dropdown-menu";
import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { ChevronDown, CreditCard, Menu as MenuIcon, RefreshCw, X, type LucideIcon } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useAuth } from "@/auth/session";
import { setLang } from "@/i18n";
import { APP_VERSION, useNewerDashboard } from "@/lib/version";
import { Button, cx } from "@/ui";
import { Logo } from "./Logo";
import { getTheme, setTheme, type Theme } from "./theme";

export interface NavItem {
  to: string;
  label: string;
  icon: LucideIcon;
  /** Shown in the phone tab bar (at most five). */
  tab?: boolean;
  exact?: boolean;
}

type Area = "app" | "reseller" | "admin";

/**
 * Wide screens: a fixed sidebar. Phones: a top bar with a drawer for the
 * full menu, and a bottom tab bar for the most used pages (thumb reach).
 */
export function Shell({ area, nav, banner }: { area: Area; nav: NavItem[]; /** Above every page of the area. */ banner?: ReactNode }) {
  const { t } = useTranslation();
  const [drawer, setDrawer] = useState(false);
  const path = useRouterState({ select: (s) => s.location.pathname });
  useEffect(() => setDrawer(false), [path]);
  // The drawer is a modal dialog on phones only. Close it when the window
  // grows to the sidebar layout, or it would stay modal while hidden.
  useEffect(() => {
    const wide = matchMedia("(min-width: 48rem)");
    const close = () => wide.matches && setDrawer(false);
    wide.addEventListener("change", close);
    return () => wide.removeEventListener("change", close);
  }, []);
  const tabs = nav.filter((n) => n.tab).slice(0, 5);

  return (
    <div className="min-h-dvh md:grid md:grid-cols-[15rem_1fr]">
      <aside className="sticky top-0 hidden h-dvh flex-col border-r border-line bg-surface md:flex">
        <div className="flex h-14 items-center border-b border-line px-4">
          <Logo />
        </div>
        <AreaSwitch area={area} />
        <nav aria-label={t("nav.main")} className="min-h-0 overflow-y-auto">
          <NavList nav={nav} path={path} />
        </nav>
        <div className="mt-auto border-t border-line p-2">
          <AccountMenu />
        </div>
      </aside>

      {/* The trigger sets aria-expanded/aria-controls and gets focus back on close. */}
      <D.Root open={drawer} onOpenChange={setDrawer}>
        <header className="sticky top-0 z-30 flex h-13 items-center justify-between border-b border-line bg-surface/95 px-3 backdrop-blur md:hidden">
          <D.Trigger className="rounded p-2 -ml-1 hover:bg-surface-2" aria-label={t("nav.openMenu")}>
            <MenuIcon size={20} aria-hidden />
          </D.Trigger>
          <Logo />
          <AccountMenu compact />
        </header>
        <D.Portal>
          <D.Overlay className="fixed inset-0 z-40 bg-black/40 md:hidden" />
          <D.Content
            aria-describedby={undefined}
            className="fixed inset-y-0 left-0 z-50 flex w-[82%] max-w-xs flex-col bg-surface shadow-xl focus:outline-none md:hidden"
          >
            <D.Title className="sr-only">{t("nav.main")}</D.Title>
            <div className="flex h-13 items-center justify-between border-b border-line px-3">
              <Logo />
              <D.Close className="rounded p-2 hover:bg-surface-2" aria-label={t("common.close")}>
                <X size={20} aria-hidden />
              </D.Close>
            </div>
            <AreaSwitch area={area} />
            <nav aria-label={t("nav.main")} className="min-h-0 overflow-y-auto">
              <NavList nav={nav} path={path} />
            </nav>
            <p className="num mt-auto border-t border-line px-4 py-3 text-[12px] text-muted safe-bottom">{t("version.app", { v: APP_VERSION })}</p>
          </D.Content>
        </D.Portal>
      </D.Root>

      <main className={cx("min-w-0 px-4 pt-5 pb-8 sm:px-6 md:px-8 md:pt-7", tabs.length > 0 && "pb-24 md:pb-8")}>
        <div className="mx-auto max-w-6xl">
          <UpdateBanner />
          {banner}
          <Outlet />
        </div>
      </main>

      {tabs.length > 0 && (
        <nav aria-label={t("nav.tabs")} className="fixed inset-x-0 bottom-0 z-30 border-t border-line bg-surface safe-bottom md:hidden">
          <ul className="grid" style={{ gridTemplateColumns: `repeat(${tabs.length}, 1fr)` }}>
            {tabs.map((n) => {
              const active = isActive(path, n);
              return (
                <li key={n.to}>
                  <Link
                    to={n.to}
                    className={cx("flex h-15 flex-col items-center justify-center gap-0.5 text-[11.5px]", active ? "text-ink font-medium" : "text-muted")}
                  >
                    <n.icon size={20} strokeWidth={active ? 2.2 : 1.8} />
                    {n.label}
                  </Link>
                </li>
              );
            })}
          </ul>
        </nav>
      )}
    </div>
  );
}

const isActive = (path: string, n: NavItem) => (n.exact ? path === n.to : path === n.to || path.startsWith(n.to + "/"));

function NavList({ nav, path }: { nav: NavItem[]; path: string }) {
  return (
    <ul className="flex flex-col gap-0.5 p-2">
      {nav.map((n) => {
        const active = isActive(path, n);
        return (
          <li key={n.to}>
            <Link
              to={n.to}
              className={cx(
                "flex h-9 items-center gap-2.5 rounded-[var(--radius)] px-2.5 text-sm",
                active ? "bg-surface-2 font-medium text-ink" : "text-ink-2 hover:bg-surface-2 hover:text-ink",
              )}
            >
              <n.icon size={17} strokeWidth={1.8} className={active ? "text-ink" : "text-muted"} />
              {n.label}
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

function AreaSwitch({ area }: { area: Area }) {
  const { t } = useTranslation();
  const { isStaff, isReseller } = useAuth();
  const areas: { id: Area; to: string; show: boolean }[] = [
    { id: "app", to: "/app", show: true },
    { id: "reseller", to: "/reseller", show: isReseller },
    { id: "admin", to: "/admin", show: isStaff },
  ];
  const visible = areas.filter((a) => a.show);
  if (visible.length < 2) return null;
  return (
    <div className="border-b border-line p-2">
      <div className="grid gap-1 rounded-[var(--radius)] bg-surface-2 p-1" style={{ gridTemplateColumns: `repeat(${visible.length}, 1fr)` }}>
        {visible.map((a) => (
          <Link
            key={a.id}
            to={a.to}
            className={cx(
              "rounded-[var(--radius-sm)] py-1 text-center text-[12.5px]",
              a.id === area ? "bg-surface font-medium text-ink shadow-[0_1px_2px_rgba(0,0,0,0.08)]" : "text-muted hover:text-ink",
            )}
          >
            {t(`area.${a.id}`)}
          </Link>
        ))}
      </div>
    </div>
  );
}

function AccountMenu({ compact }: { compact?: boolean }) {
  const { t, i18n } = useTranslation();
  const { profile, signOut } = useAuth();
  const [theme, setThemeState] = useState<Theme>(getTheme());
  // A card account has no e-mail address (its address is a placeholder):
  // it is shown by its card's last digits (ADR-0031).
  const card = profile?.kind === "card";
  const contact = card ? t("account.cardLabel", { last4: profile.card_last4 ?? "" }) : (profile?.email ?? "");
  const name = profile?.display_name || contact;
  const initial = (name[0] ?? "?").toUpperCase();
  const item = "flex h-9 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-sm outline-none data-[highlighted]:bg-surface-2";
  return (
    <Menu.Root>
      <Menu.Trigger
        className={cx(
          "flex items-center gap-2 rounded-[var(--radius)] text-left hover:bg-surface-2",
          compact ? "p-1.5" : "w-full p-2",
        )}
        aria-label={t("account.menu")}
      >
        <span className="grid size-7 shrink-0 place-items-center rounded-full bg-ink text-[12px] font-semibold text-bg">
          {card && !profile.display_name ? <CreditCard size={14} aria-hidden /> : initial}
        </span>
        {!compact && (
          <>
            <span className="min-w-0 flex-1 truncate text-sm">{name}</span>
            <ChevronDown size={15} className="text-muted" />
          </>
        )}
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content
          align="end"
          sideOffset={6}
          className="z-50 min-w-56 rounded-[var(--radius-md)] border border-line bg-surface p-1 shadow-[0_8px_24px_rgba(0,0,0,0.14)]"
        >
          <div className="px-2.5 py-2 text-[13px] text-muted">
            <div className="truncate font-medium text-ink">{profile?.display_name || t("account.noName")}</div>
            <div className="truncate">{contact}</div>
          </div>
          <Menu.Separator className="my-1 h-px bg-line" />
          <Menu.Item asChild className={item}>
            <Link to="/app/account">{t("nav.account")}</Link>
          </Menu.Item>
          <Menu.Separator className="my-1 h-px bg-line" />
          <MenuRow label={t("account.language")}>
            <Seg
              value={i18n.language}
              options={[
                ["en", "EN"],
                ["bn", "বাং"],
              ]}
              onChange={(v) => setLang(v as "en" | "bn")}
            />
          </MenuRow>
          <MenuRow label={t("account.theme")}>
            <Seg
              value={theme}
              options={[
                ["light", t("account.light")],
                ["dark", t("account.dark")],
                ["system", t("account.auto")],
              ]}
              onChange={(v) => {
                setTheme(v as Theme);
                setThemeState(v as Theme);
              }}
            />
          </MenuRow>
          <Menu.Separator className="my-1 h-px bg-line" />
          <Menu.Item className={item} onSelect={() => void signOut()}>
            {t("account.signOut")}
          </Menu.Item>
          <Menu.Separator className="my-1 h-px bg-line" />
          <p className="num px-2.5 pt-1 pb-1.5 text-[12px] text-muted">{t("version.app", { v: APP_VERSION })}</p>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}

function MenuRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3 px-2.5 py-1.5 text-sm">
      <span className="text-ink-2">{label}</span>
      {children}
    </div>
  );
}

function Seg({ value, options, onChange }: { value: string; options: [string, string][]; onChange: (v: string) => void }) {
  return (
    <div className="flex rounded-[var(--radius-sm)] border border-line p-0.5">
      {options.map(([v, l]) => (
        <button
          key={v}
          type="button"
          onClick={() => onChange(v)}
          className={cx("rounded-[2px] px-2 py-0.5 text-[12px]", v === value ? "bg-ink text-bg" : "text-muted hover:text-ink")}
        >
          {l}
        </button>
      ))}
    </div>
  );
}

/**
 * Shown when Nginx serves another dashboard release than the one this tab
 * runs (after a deploy), so the user reloads instead of talking to a newer
 * API with old code.
 */
function UpdateBanner() {
  const { t } = useTranslation();
  const newer = useNewerDashboard();
  if (!newer) return null;
  return (
    <div role="status" className="mb-4 flex items-center gap-3 rounded-[var(--radius-md)] border border-line bg-surface px-3.5 py-3">
      <RefreshCw size={18} className="shrink-0 text-info" aria-hidden />
      <div className="min-w-0 flex-1 text-sm">
        <div className="font-medium">{t("version.updateTitle")}</div>
        <div className="text-[13px] text-muted">{t("version.updateBody", { v: newer })}</div>
      </div>
      <Button size="sm" onClick={() => location.reload()}>
        {t("version.reload")}
      </Button>
    </div>
  );
}
