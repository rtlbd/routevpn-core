import {
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  Navigate,
  Outlet,
} from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { useAuth } from "@/auth/session";
import { AppArea, AdminArea, ResellerArea } from "@/layout/areas";
import {
  validateAppInfoSearch,
  validateAuditSearch,
  validateNodesSearch,
  validatePaymentsSearch,
  validatePeersSearch,
  validateCustomersSearch,
  validateResellersSearch,
  validateSessionsSearch,
  validateSubscriptionsSearch,
  validateUsersSearch,
  validateResellerApiSearch,
} from "@/lib/search";

const root = createRootRoute({ component: Outlet, notFoundComponent: () => <Navigate to="/" /> });

// Public pages. A signed-in visitor to /login goes home.
const guest = createRoute({ getParentRoute: () => root, id: "guest", component: Guest });
function Guest() {
  const { status } = useAuth();
  if (status === "booting") return <Splash />;
  if (status === "signed-in" && location.pathname !== "/verify-email") return <Navigate to="/" />;
  return <Outlet />;
}
const login = createRoute({ getParentRoute: () => guest, path: "/login", component: lazyRouteComponent(() => import("@/pages/auth/Login")) });
const card = createRoute({ getParentRoute: () => guest, path: "/card", component: () => <Navigate to="/login" search={{ with: "card" }} /> });
const register = createRoute({ getParentRoute: () => guest, path: "/register", component: lazyRouteComponent(() => import("@/pages/auth/Register")) });
const forgot = createRoute({
  getParentRoute: () => guest,
  path: "/forgot-password",
  component: lazyRouteComponent(() => import("@/pages/auth/Recovery"), "ForgotPassword"),
});
const reset = createRoute({
  getParentRoute: () => root,
  path: "/reset-password",
  component: lazyRouteComponent(() => import("@/pages/auth/Recovery"), "ResetPassword"),
});
const verify = createRoute({
  getParentRoute: () => root,
  path: "/verify-email",
  component: lazyRouteComponent(() => import("@/pages/auth/Recovery"), "VerifyEmail"),
});

// The FAQ, privacy policy and terms of service, for everyone (ADR-0053).
// Older apps and the stores open these addresses: do not rename them.
const faq = createRoute({ getParentRoute: () => root, path: "/faq", component: lazyRouteComponent(() => import("@/pages/TextPage"), "FaqPage") });
const privacy = createRoute({ getParentRoute: () => root, path: "/privacy", component: lazyRouteComponent(() => import("@/pages/TextPage"), "PrivacyPage") });
const terms = createRoute({ getParentRoute: () => root, path: "/terms", component: lazyRouteComponent(() => import("@/pages/TextPage"), "TermsPage") });

// Signed-in pages.
const authed = createRoute({ getParentRoute: () => root, id: "authed", component: Authed });
function Authed() {
  const { status } = useAuth();
  if (status === "booting") return <Splash />;
  if (status === "anonymous") {
    const next = location.pathname + location.search;
    return <Navigate to="/login" search={next !== "/" ? { next } : {}} />;
  }
  return <Outlet />;
}
// "/" is the public home page; a signed-in visitor goes to their area.
const Landing = lazyRouteComponent(() => import("@/pages/Landing"));
const home = createRoute({ getParentRoute: () => root, path: "/", component: Home });
function Home() {
  const { status, isStaff } = useAuth();
  if (status === "booting") return <Splash />;
  if (status === "signed-in") return <Navigate to={isStaff ? "/admin" : "/app"} />;
  return <Landing />;
}

// Customer area.
const app = createRoute({ getParentRoute: () => authed, path: "/app", component: AppArea });
const appR0 = createRoute({ getParentRoute: () => app, path: "/", component: lazyRouteComponent(() => import("@/pages/app/Overview")) });
const appR1 = createRoute({ getParentRoute: () => app, path: "/devices", component: lazyRouteComponent(() => import("@/pages/app/Devices")) });
const appR2 = createRoute({ getParentRoute: () => app, path: "/servers", component: lazyRouteComponent(() => import("@/pages/app/Servers")) });
const appR3 = createRoute({ getParentRoute: () => app, path: "/plans", component: lazyRouteComponent(() => import("@/pages/app/Plans")) });
const appR4 = createRoute({ getParentRoute: () => app, path: "/billing", component: lazyRouteComponent(() => import("@/pages/app/Wallet")) });
const appR7 = createRoute({ getParentRoute: () => app, path: "/billing/history", component: lazyRouteComponent(() => import("@/pages/app/BillingHistory")) });
const appR5 = createRoute({ getParentRoute: () => app, path: "/notifications", component: lazyRouteComponent(() => import("@/pages/app/Notifications")) });
const appR6 = createRoute({ getParentRoute: () => app, path: "/account", component: lazyRouteComponent(() => import("@/pages/app/Account")) });
const appRoutes = [appR0, appR1, appR2, appR3, appR4, appR5, appR6, appR7] as const;

// Reseller area.
const reseller = createRoute({
  getParentRoute: () => authed,
  path: "/reseller",
  component: ResellerArea,
});
const resR0 = createRoute({ getParentRoute: () => reseller, path: "/", component: lazyRouteComponent(() => import("@/pages/reseller/Wallet")) });
const resR1 = createRoute({ getParentRoute: () => reseller, path: "/customers", validateSearch: validateCustomersSearch, component: lazyRouteComponent(() => import("@/pages/reseller/Customers")) });
const resR2 = createRoute({ getParentRoute: () => reseller, path: "/customers/$userId", component: lazyRouteComponent(() => import("@/pages/reseller/Customer")) });
const resR3 = createRoute({ getParentRoute: () => reseller, path: "/cards", component: lazyRouteComponent(() => import("@/pages/reseller/Cards")) });
const resR4 = createRoute({ getParentRoute: () => reseller, path: "/api", validateSearch: validateResellerApiSearch, component: lazyRouteComponent(() => import("@/pages/reseller/Api")) });
const resellerRoutes = [resR0, resR1, resR2, resR3, resR4] as const;

// Staff area. List filters live in the URL (validated in lib/search.ts).
const admin = createRoute({ getParentRoute: () => authed, path: "/admin", component: AdminArea });
const admR0 = createRoute({ getParentRoute: () => admin, path: "/", component: lazyRouteComponent(() => import("@/pages/admin/Overview")) });
const admR1 = createRoute({ getParentRoute: () => admin, path: "/users", validateSearch: validateUsersSearch, component: lazyRouteComponent(() => import("@/pages/admin/Users")) });
const admR2 = createRoute({ getParentRoute: () => admin, path: "/users/$userId", component: lazyRouteComponent(() => import("@/pages/admin/User")) });
const admR3 = createRoute({ getParentRoute: () => admin, path: "/roles", component: lazyRouteComponent(() => import("@/pages/admin/Roles")) });
const admR4 = createRoute({ getParentRoute: () => admin, path: "/plans", component: lazyRouteComponent(() => import("@/pages/admin/Plans")) });
const admR5 = createRoute({ getParentRoute: () => admin, path: "/subscriptions", validateSearch: validateSubscriptionsSearch, component: lazyRouteComponent(() => import("@/pages/admin/Subscriptions")) });
const admR6 = createRoute({ getParentRoute: () => admin, path: "/nodes", validateSearch: validateNodesSearch, component: lazyRouteComponent(() => import("@/pages/admin/Nodes")) });
const admR7 = createRoute({ getParentRoute: () => admin, path: "/nodes/$nodeId", component: lazyRouteComponent(() => import("@/pages/admin/Node")) });
const admR8 = createRoute({ getParentRoute: () => admin, path: "/peers", validateSearch: validatePeersSearch, component: lazyRouteComponent(() => import("@/pages/admin/Peers")) });
const admR9 = createRoute({ getParentRoute: () => admin, path: "/payments", validateSearch: validatePaymentsSearch, component: lazyRouteComponent(() => import("@/pages/admin/Payments")) });
const admR10 = createRoute({ getParentRoute: () => admin, path: "/cards", component: lazyRouteComponent(() => import("@/pages/admin/Cards")) });
const admR11 = createRoute({ getParentRoute: () => admin, path: "/resellers", validateSearch: validateResellersSearch, component: lazyRouteComponent(() => import("@/pages/admin/Resellers")) });
const admR12 = createRoute({ getParentRoute: () => admin, path: "/resellers/$resellerId", component: lazyRouteComponent(() => import("@/pages/admin/Reseller")) });
const admR13 = createRoute({ getParentRoute: () => admin, path: "/audit", validateSearch: validateAuditSearch, component: lazyRouteComponent(() => import("@/pages/admin/Audit")) });
const admR14 = createRoute({ getParentRoute: () => admin, path: "/pricing", component: lazyRouteComponent(() => import("@/pages/admin/Pricing")) });
const admR15 = createRoute({ getParentRoute: () => admin, path: "/sessions", validateSearch: validateSessionsSearch, component: lazyRouteComponent(() => import("@/pages/admin/Sessions")) });
const admR16 = createRoute({ getParentRoute: () => admin, path: "/vpn-settings", component: lazyRouteComponent(() => import("@/pages/admin/VpnSettings")) });
const admR17 = createRoute({ getParentRoute: () => admin, path: "/app-info", validateSearch: validateAppInfoSearch, component: lazyRouteComponent(() => import("@/pages/admin/AppInfo")) });
const admR18 = createRoute({ getParentRoute: () => admin, path: "/backups", component: lazyRouteComponent(() => import("@/pages/admin/Backups")) });
const admR19 = createRoute({ getParentRoute: () => admin, path: "/system", component: lazyRouteComponent(() => import("@/pages/admin/System")) });
const adminRoutes = [admR0, admR1, admR2, admR3, admR4, admR5, admR6, admR7, admR8, admR9, admR10, admR11, admR12, admR13, admR14, admR15, admR16, admR17, admR18, admR19] as const;

const tree = root.addChildren([
  guest.addChildren([login, card, register, forgot]),
  faq,
  privacy,
  terms,
  home,
  reset,
  verify,
  authed.addChildren([
    app.addChildren([...appRoutes]),
    reseller.addChildren([...resellerRoutes]),
    admin.addChildren([...adminRoutes]),
  ]),
]);

export const router = createRouter({ routeTree: tree, defaultPreload: "intent", scrollRestoration: true });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

export function Splash() {
  const { t } = useTranslation();
  return (
    <div className="grid min-h-dvh place-items-center" role="status">
      <span className="size-5 animate-spin rounded-full border-2 border-line-strong border-r-transparent" aria-hidden />
      <span className="sr-only">{t("common.loading")}</span>
    </div>
  );
}
