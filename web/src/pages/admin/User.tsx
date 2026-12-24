import { useQuery } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "@/api/client";
import { useAuth } from "@/auth/session";
import { dateTime, moneyShort } from "@/lib/format";
import { Badge, DefList, ErrorNote, PageHeader, Panel } from "@/ui";
import { BackLink } from "../BackLink";
import { Status } from "../status";
import { ActionButton } from "./common";
import { CardPanel, cardAccountName } from "./user/CardPanel";
import { CustomerPrices } from "./user/CustomerPrices";
import { Devices } from "./user/Devices";
import { Payments } from "./user/Payments";
import { Roles } from "./user/Roles";
import { SessionsPanel } from "./user/SessionsPanel";
import { SubscriptionPanel } from "./user/SubscriptionPanel";
import { UsagePanel } from "./user/UsagePanel";
import { WalletPanel } from "./user/WalletPanel";
import { useUserBalance } from "../wallet/adminData";

export { PaymentTable } from "./user/PaymentTable";

export default function User() {
  const { t } = useTranslation();
  const { can, profile } = useAuth();
  const { userId } = useParams({ strict: false }) as { userId: string };
  const navigate = useNavigate();
  const key = ["admin", "user", userId];
  const user = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/api/v1/admin/users/{userID}", { params: { path: { userID: userId } } })).then((r) => r.data) });
  const u = user.data;
  const self = profile?.id === userId;
  const path = { userID: userId };
  const wallet = useUserBalance(userId, can("payments:read")).data;
  return (
    <>
      <PageHeader
        back={<BackLink to="/admin/users" label={t("nav.users")} />}
        title={u ? (u.card ? t("cards.accountTitle", { name: cardAccountName(u.card) }) : u.email) : "…"}
        description={u?.display_name ?? undefined}
        actions={
          u &&
          !self && (
            <>
              {can("users:suspend") && u.status === "active" && (
                <ActionButton
                  label={t("admin.suspend")}
                  title={t("admin.suspendUser")}
                  body={t("admin.suspendUserBody")}
                  reason
                  variant="danger"
                  action={(reason) => unwrap(api.POST("/api/v1/admin/users/{userID}/suspend", { params: { path }, body: { reason } }))}
                  invalidate={[key]}
                />
              )}
              {can("users:suspend") && u.status === "suspended" && (
                <ActionButton
                  label={t("admin.reactivate")}
                  title={t("admin.reactivateUser")}
                  action={() => unwrap(api.POST("/api/v1/admin/users/{userID}/reactivate", { params: { path } }))}
                  invalidate={[key]}
                />
              )}
              {can("users:delete") && u.status !== "deleted" && (
                <ActionButton
                  label={t("admin.deleteUser")}
                  title={t("admin.deleteUser")}
                  body={
                    <>
                      {t("admin.deleteUserBody")}
                      {!!wallet?.balance_minor && <p className="mt-2 font-medium text-danger">{t("adminWallet.lost", { amount: moneyShort(wallet.balance_minor, wallet.currency) })}</p>}
                    </>
                  }
                  variant="danger"
                  action={async () => {
                    await unwrap(api.DELETE("/api/v1/admin/users/{userID}", { params: { path } }));
                    await navigate({ to: "/admin/users" });
                  }}
                  invalidate={[["admin", "users"]]}
                />
              )}
            </>
          )
        }
      />
      <ErrorNote error={user.error} />
      {u && (
        <div className="grid gap-5 lg:grid-cols-2">
          <Panel title={t("account.profile")}>
            <DefList
              items={[
                [t("common.status"), <span className="flex flex-wrap items-center gap-2"><Status value={u.status} />{u.suspended_reason && <span className="text-[13px] text-muted">{u.suspended_reason}</span>}</span>],
                ...(u.kind === "card" ? ([[t("cards.accountKind"), t("cards.accountKindValue")]] as [string, string][]) : []),
                [t("auth.email"), u.email_verified_at ? <>{u.email} <Badge tone="ok">{t("account.verified")}</Badge></> : <>{u.email} <Badge tone="warn">{t("account.unverified")}</Badge></>],
                [t("admin.lastLogin"), u.last_login_at ? dateTime(u.last_login_at) : t("devices.never")],
                [t("admin.created"), dateTime(u.created_at)],
                [t("admin.timezone"), `${u.timezone} · ${u.locale}`],
                ["ID", <span className="font-mono text-[12.5px]">{u.id}</span>],
              ]}
            />
          </Panel>
          {u.card && <CardPanel userId={userId} card={u.card} />}
          {can("payments:read") && <WalletPanel key={userId} userId={userId} closed={self || u.status === "deleted"} />}
          {can("roles:read") && <Roles userId={userId} self={self} />}
          {can("subscriptions:read") && <SubscriptionPanel userId={userId} self={self} />}
          {can("usage:read") && <UsagePanel userId={userId} />}
          {can("devices:read") && (
            <div className="lg:col-span-2">
              <Devices userId={userId} />
            </div>
          )}
          {can("plans:read") && <CustomerPrices userId={userId} />}
          {can("payments:read") && (
            <div className="lg:col-span-2">
              <Payments userId={userId} self={self} />
            </div>
          )}
          {can("sessions:read") && (
            <div className="lg:col-span-2">
              <SessionsPanel userId={userId} />
            </div>
          )}
        </div>
      )}
    </>
  );
}
