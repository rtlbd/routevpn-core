package v1

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
	"github.com/rtlbd/routevpn-core/internal/wallet"
)

// Deps are the services behind the v1 endpoints.
type Deps struct {
	Log   *slog.Logger
	Auth  *auth.Service
	Users *users.Service
	Admin *admin.Service
	// Audit reads the audit log (the database pool).
	Audit         audit.Querier
	Plans         *plans.Service
	Subscriptions *subscriptions.Service
	Devices       *devices.Service
	Nodes         *nodes.Service
	VPN           *vpn.Service
	// Engines serves the Core-managed engine settings (ADR-0035).
	Engines *engines.Service
	// Backups manages backups, destinations and restores (ADR-0042).
	Backups  *backups.Manager
	Payments *payments.Service
	// Wallet keeps the customers' prepaid balances (ADR-0054).
	Wallet   *wallet.Service
	Cards    *cards.Service
	Reseller *reseller.Service
	Usage    *usage.Service
	// Passkeys serves sign-in with a passkey and the caller's passkeys
	// (ADR-0043).
	Passkeys *auth.Passkeys
	// System serves the System page (ADR-0044).
	System *sysinfo.Service
	// Pool serves the notification inbox.
	Pool database.DBTX
	// Idempotency stores Idempotency-Key records for the POST endpoints
	// listed in idempotentRoutes.
	Idempotency *idempotency.Store
	// Now defaults to time.Now.
	Now func() time.Time
	// NodeSetup configures the one-command node setup (ADR-0030).
	NodeSetup NodeSetup
	// AppRelease answers GET /api/v1/app/config.
	AppRelease AppRelease
	// AppInfo serves the links and texts the mobile apps show, in
	// GET /api/v1/app/config and the admin endpoints (ADR-0038).
	AppInfo *appinfo.Service
	// SiteURL is where the dashboard and the public pages are served
	// ("https://app.example.com"), or empty when not known.
	SiteURL string
	// WebCookieInsecure drops the Secure attribute and the __Secure- prefix
	// from the web refresh cookie, for development stacks served over plain
	// HTTP (ADR-0029). Never set in production.
	WebCookieInsecure bool
}

type handlers struct{ Deps }

// wrap adapts a handler that returns an error.
func (h *handlers) wrap(fn func(w http.ResponseWriter, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			httpx.WriteError(w, r, h.Log, apiError(err))
		}
	}
}

// AdminRoute is one administrative endpoint and the permission it requires.
type AdminRoute struct {
	Method     string
	Pattern    string // relative to /api/v1/admin
	Permission authctx.Permission
	handler    func(w http.ResponseWriter, r *http.Request) error
}

// adminRoutes is the single table of administrative endpoints: an admin
// route cannot be mounted without declaring its permission.
func (h *handlers) adminRoutes() []AdminRoute {
	return []AdminRoute{
		{http.MethodGet, "/users", admin.PermUsersRead, h.adminSearchUsers},
		{http.MethodPost, "/users", admin.PermUsersCreate, h.adminInviteUser},
		{http.MethodGet, "/users/{userID}", admin.PermUsersRead, h.adminGetUser},
		{http.MethodPatch, "/users/{userID}", admin.PermUsersWrite, h.adminUpdateUser},
		{http.MethodDelete, "/users/{userID}", admin.PermUsersDelete, h.adminDeleteUser},
		{http.MethodPost, "/users/{userID}/suspend", admin.PermUsersSuspend, h.adminSuspendUser},
		{http.MethodPost, "/users/{userID}/reactivate", admin.PermUsersSuspend, h.adminReactivateUser},
		{http.MethodGet, "/users/{userID}/roles", admin.PermRolesRead, h.adminGetUserRoles},
		{http.MethodPut, "/users/{userID}/roles", admin.PermRolesAssign, h.adminSetUserRoles},
		{http.MethodGet, "/users/{userID}/sessions", admin.PermSessionsRead, h.adminListSessions},
		{http.MethodDelete, "/users/{userID}/sessions", admin.PermSessionsRevoke, h.adminRevokeSessions},
		{http.MethodGet, "/roles", admin.PermRolesRead, h.adminListRoles},
		{http.MethodPost, "/roles", admin.PermRolesWrite, h.adminCreateRole},
		{http.MethodGet, "/roles/{roleID}", admin.PermRolesRead, h.adminGetRole},
		{http.MethodPatch, "/roles/{roleID}", admin.PermRolesWrite, h.adminUpdateRole},
		{http.MethodDelete, "/roles/{roleID}", admin.PermRolesWrite, h.adminDeleteRole},
		{http.MethodGet, "/permissions", admin.PermRolesRead, h.adminListPermissions},
		{http.MethodGet, "/audit-logs", admin.PermAuditRead, h.adminListAudit},

		{http.MethodGet, "/plans", admin.PermPlansRead, h.adminListPlans},
		{http.MethodPost, "/plans", admin.PermPlansWrite, h.adminCreatePlan},
		{http.MethodGet, "/plans/{planID}", admin.PermPlansRead, h.adminGetPlan},
		{http.MethodPatch, "/plans/{planID}", admin.PermPlansWrite, h.adminUpdatePlan},

		{http.MethodGet, "/subscriptions", admin.PermSubscriptionsRead, h.adminListSubscriptions},
		{http.MethodPost, "/subscriptions", admin.PermSubscriptionsWrite, h.adminGrantSubscription},
		{http.MethodGet, "/subscriptions/{subscriptionID}", admin.PermSubscriptionsRead, h.adminGetSubscription},
		{http.MethodGet, "/subscriptions/{subscriptionID}/history", admin.PermSubscriptionsRead, h.adminSubscriptionHistory},
		{http.MethodPost, "/subscriptions/{subscriptionID}/extend", admin.PermSubscriptionsWrite, h.adminExtendSubscription},
		{http.MethodPost, "/subscriptions/{subscriptionID}/suspend", admin.PermSubscriptionsWrite, h.adminSuspendSubscription},
		{http.MethodPost, "/subscriptions/{subscriptionID}/reactivate", admin.PermSubscriptionsWrite, h.adminReactivateSubscription},
		{http.MethodPost, "/subscriptions/{subscriptionID}/cancel", admin.PermSubscriptionsWrite, h.adminCancelSubscription},
		{http.MethodPost, "/subscriptions/{subscriptionID}/withdraw-cancellation", admin.PermSubscriptionsWrite, h.adminWithdrawCancellation},

		{http.MethodGet, "/users/{userID}/devices", admin.PermDevicesRead, h.adminListUserDevices},
		{http.MethodGet, "/devices/{deviceID}", admin.PermDevicesRead, h.adminGetDevice},
		{http.MethodGet, "/devices/{deviceID}/connections", admin.PermDevicesRead, h.adminListDeviceConnections},
		{http.MethodPost, "/devices/{deviceID}/revoke", admin.PermDevicesRevoke, h.adminRevokeDevice},

		{http.MethodGet, "/nodes", admin.PermNodesRead, h.adminListNodes},
		{http.MethodPost, "/nodes", admin.PermNodesWrite, h.adminCreateNode},
		{http.MethodGet, "/nodes/{nodeID}", admin.PermNodesRead, h.adminGetNode},
		{http.MethodPatch, "/nodes/{nodeID}", admin.PermNodesWrite, h.adminUpdateNode},
		{http.MethodPost, "/nodes/{nodeID}/enable", admin.PermNodesWrite, h.adminNodeState(nodes.StateEnabled)},
		{http.MethodPost, "/nodes/{nodeID}/disable", admin.PermNodesWrite, h.adminNodeState(nodes.StateDisabled)},
		{http.MethodPost, "/nodes/{nodeID}/maintenance", admin.PermNodesWrite, h.adminNodeState(nodes.StateMaintenance)},
		{http.MethodPost, "/nodes/{nodeID}/drain", admin.PermNodesWrite, h.adminNodeState(nodes.StateDraining)},
		// The operator's fleet opt-in (ADR-0048, security review S1).
		{http.MethodPut, "/nodes/{nodeID}/fleet", admin.PermNodesWrite, h.adminSetNodeFleet},
		// Also needs nodes:enrol (it revokes the node's credentials), checked
		// by the service.
		{http.MethodPost, "/nodes/{nodeID}/decommission", admin.PermNodesWrite, h.adminDecommissionNode},
		{http.MethodDelete, "/nodes/{nodeID}", admin.PermNodesWrite, h.adminDeleteNode},
		{http.MethodPost, "/nodes/{nodeID}/enrolment-token", admin.PermNodesEnrol, h.adminIssueEnrolmentToken},
		{http.MethodGet, "/nodes/{nodeID}/certificates", admin.PermNodesRead, h.adminListNodeCertificates},
		{http.MethodPost, "/nodes/{nodeID}/certificates/{certificateID}/revoke", admin.PermNodesEnrol, h.adminRevokeNodeCertificate},
		{http.MethodGet, "/nodes/{nodeID}/heartbeats", admin.PermNodesRead, h.adminListNodeHeartbeats},
		{http.MethodGet, "/nodes/{nodeID}/metrics", admin.PermNodesRead, h.adminNodeMetrics},
		{http.MethodGet, "/nodes/{nodeID}/ip-pool", admin.PermNodesRead, h.adminGetNodePool},
		{http.MethodPut, "/nodes/{nodeID}/ip-pool", admin.PermNodesWrite, h.adminSetNodePool},
		{http.MethodGet, "/nodes/{nodeID}/ip-pools", admin.PermNodesRead, h.adminListNodePools},
		{http.MethodPut, "/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}", admin.PermNodesWrite, h.adminSetEnginePool},
		{http.MethodDelete, "/nodes/{nodeID}/engines/{engineID}/ip-pools/{family}", admin.PermNodesWrite, h.adminDeleteEnginePool},
		{http.MethodPost, "/nodes/{nodeID}/reconcile", admin.PermNodesWrite, h.adminReconcileNode},
		// One-command setup (ADR-0030). Setup also needs nodes:write, which
		// the service checks.
		{http.MethodPost, "/nodes/setup", admin.PermNodesEnrol, h.adminSetupNode},
		{http.MethodPost, "/nodes/{nodeID}/setup-command", admin.PermNodesEnrol, h.adminNodeSetupCommand},
		{http.MethodPost, "/nodes/{nodeID}/probe", admin.PermNodesWrite, h.adminProbeNode},
		{http.MethodGet, "/vpn/settings", admin.PermNodesRead, h.adminGetVPNSettings},
		{http.MethodPut, "/vpn/settings", admin.PermNodesWrite, h.adminSaveVPNSettings},
		{http.MethodPost, "/vpn/settings/preview", admin.PermNodesRead, h.adminPreviewVPNSettings},
		// The fleet's pools and installations (ADR-0048 Phase 3): read only.
		{http.MethodGet, "/vpn/fleet", admin.PermNodesRead, h.adminGetVPNFleet},

		{http.MethodGet, "/peers", admin.PermPeersRead, h.adminListPeers},
		{http.MethodGet, "/peers/{peerID}", admin.PermPeersRead, h.adminGetPeer},
		{http.MethodPost, "/peers/{peerID}/revoke", admin.PermPeersRevoke, h.adminRevokePeer},
		{http.MethodGet, "/vpn-sessions", admin.PermPeersRead, h.adminListVPNSessions},

		{http.MethodGet, "/payments", admin.PermPaymentsRead, h.adminListPayments},
		{http.MethodPost, "/payments", admin.PermPaymentsWrite, h.adminRecordPayment},
		{http.MethodGet, "/payments/{paymentID}", admin.PermPaymentsRead, h.adminGetPayment},
		{http.MethodPost, "/payments/{paymentID}/approve", admin.PermPaymentsWrite, h.adminApprovePayment},
		{http.MethodPost, "/payments/{paymentID}/refund", admin.PermPaymentsRefund, h.adminRefundPayment},
		{http.MethodGet, "/invoices", admin.PermPaymentsRead, h.adminListInvoices},
		{http.MethodGet, "/invoices/{invoiceID}", admin.PermPaymentsRead, h.adminGetInvoice},
		{http.MethodGet, "/transactions", admin.PermPaymentsRead, h.adminListTransactions},

		// Customers' prepaid wallets (ADR-0054).
		{http.MethodGet, "/wallet/summary", admin.PermPaymentsRead, h.adminWalletSummary},
		{http.MethodGet, "/wallet/settings", admin.PermPaymentsRead, h.adminGetWalletSettings},
		{http.MethodPut, "/wallet/settings", admin.PermPaymentsWrite, h.adminSetWalletSettings},
		{http.MethodGet, "/wallet/topups", admin.PermPaymentsRead, h.adminListWalletTopups},
		{http.MethodPost, "/wallet/topups/{topupID}/approve", admin.PermPaymentsWrite, h.adminApproveWalletTopup},
		{http.MethodPost, "/wallet/topups/{topupID}/reject", admin.PermPaymentsWrite, h.adminRejectWalletTopup},
		{http.MethodGet, "/users/{userID}/wallet", admin.PermPaymentsRead, h.adminGetUserWallet},
		{http.MethodGet, "/users/{userID}/wallet/auto-renew", admin.PermPaymentsRead, h.adminGetUserAutoRenew},
		{http.MethodGet, "/users/{userID}/wallet/transactions", admin.PermPaymentsRead, h.adminUserWalletTransactions},
		{http.MethodPost, "/users/{userID}/wallet/topups", admin.PermPaymentsWrite, h.adminTopUpUserWallet},
		{http.MethodPost, "/users/{userID}/wallet/adjust", admin.PermPaymentsWrite, h.adminAdjustUserWallet},

		// Card manager (ADR-0032). Creating a reseller's batch also needs
		// resellers:write, which the reseller service checks.
		{http.MethodGet, "/card-stats", admin.PermCardsRead, h.adminCardStats},
		{http.MethodGet, "/card-batches", admin.PermCardsRead, h.adminListCardBatches},
		{http.MethodPost, "/card-batches", admin.PermCardsWrite, h.adminCreateCardBatch},
		{http.MethodGet, "/card-batches/{batchID}", admin.PermCardsRead, h.adminGetCardBatch},
		{http.MethodPost, "/card-batches/{batchID}/approve", admin.PermCardsWrite, h.adminCardBatchAction("approve")},
		{http.MethodPost, "/card-batches/{batchID}/suspend", admin.PermCardsWrite, h.adminCardBatchAction("suspend")},
		{http.MethodPost, "/card-batches/{batchID}/reactivate", admin.PermCardsWrite, h.adminCardBatchAction("reactivate")},
		{http.MethodPost, "/card-batches/{batchID}/remove", admin.PermCardsWrite, h.adminCardBatchAction("remove")},
		{http.MethodPost, "/card-batches/{batchID}/export", admin.PermCardsWrite, h.adminExportCards},
		{http.MethodGet, "/cards", admin.PermCardsRead, h.adminListCards},
		{http.MethodPost, "/cards/reset", admin.PermCardsWrite, h.adminResetCard},
		{http.MethodPost, "/cards/{cardID}/reset", admin.PermCardsWrite, h.adminResetCardByID},
		// One card (ADR-0041): show its number (audited, rate limited),
		// suspend or reactivate it.
		{http.MethodPost, "/cards/{cardID}/reveal", admin.PermCardsReveal, h.adminRevealCard},
		{http.MethodPost, "/cards/{cardID}/suspend", admin.PermCardsWrite, h.adminCardAction("suspend")},
		{http.MethodPost, "/cards/{cardID}/reactivate", admin.PermCardsWrite, h.adminCardAction("reactivate")},

		{http.MethodGet, "/resellers", admin.PermResellersRead, h.adminListResellers},
		{http.MethodPost, "/resellers", admin.PermResellersWrite, h.adminCreateReseller},
		{http.MethodGet, "/resellers/summary", admin.PermResellersRead, h.adminResellerSummary},
		{http.MethodGet, "/resellers/default-plans", admin.PermResellersRead, h.adminResellerDefaultPlans},
		{http.MethodGet, "/resellers/{resellerID}", admin.PermResellersRead, h.adminGetReseller},
		{http.MethodPatch, "/resellers/{resellerID}", admin.PermResellersWrite, h.adminUpdateReseller},
		{http.MethodPost, "/resellers/{resellerID}/suspend", admin.PermResellersWrite, h.adminResellerStatus(true)},
		{http.MethodPost, "/resellers/{resellerID}/reactivate", admin.PermResellersWrite, h.adminResellerStatus(false)},
		{http.MethodPost, "/resellers/{resellerID}/credit", admin.PermResellersWrite, h.adminResellerWallet(false)},
		{http.MethodPost, "/resellers/{resellerID}/adjust", admin.PermResellersWrite, h.adminResellerWallet(true)},
		{http.MethodGet, "/resellers/{resellerID}/transactions", admin.PermResellersRead, h.adminResellerTransactions},
		{http.MethodGet, "/resellers/{resellerID}/plans", admin.PermResellersRead, h.adminResellerPlans},
		{http.MethodPut, "/resellers/{resellerID}/plans/{planID}", admin.PermResellersWrite, h.adminSetResellerPlan},
		{http.MethodDelete, "/resellers/{resellerID}/plans/{planID}", admin.PermResellersWrite, h.adminRemoveResellerPlan},
		{http.MethodGet, "/resellers/{resellerID}/customers", admin.PermResellersRead, h.adminResellerCustomers},
		{http.MethodGet, "/resellers/{resellerID}/business", admin.PermResellersRead, h.adminResellerBusiness},
		// The reseller's use of the API (ADR-0052).
		{http.MethodGet, "/resellers/{resellerID}/api", admin.PermResellersRead, h.adminResellerAPI},
		{http.MethodPut, "/resellers/{resellerID}/api", admin.PermResellersWrite, h.adminSetResellerAPI},
		{http.MethodPost, "/resellers/{resellerID}/api-keys/{keyID}/revoke", admin.PermResellersWrite, h.adminRevokeResellerKey},

		{http.MethodGet, "/users/{userID}/usage", admin.PermUsageRead, h.adminUserUsage},

		// Per-customer prices (00027): plan settings, so plans:* permissions.
		{http.MethodGet, "/users/{userID}/prices", admin.PermPlansRead, h.adminCustomerPrices},
		{http.MethodPut, "/users/{userID}/prices/{planID}", admin.PermPlansWrite, h.adminSetCustomerPrice},
		{http.MethodDelete, "/users/{userID}/prices/{planID}", admin.PermPlansWrite, h.adminDeleteCustomerPrice},

		// The links and texts the mobile apps show (ADR-0038).
		{http.MethodGet, "/app-info", admin.PermAppRead, h.adminGetAppInfo},
		{http.MethodPut, "/app-info", admin.PermAppWrite, h.adminSaveAppInfo},
		{http.MethodGet, "/app-pages", admin.PermAppRead, h.adminListAppPages},
		{http.MethodPut, "/app-pages/{page}", admin.PermAppWrite, h.adminSaveAppPage},

		// Backups and restores (ADR-0042). Cancelling needs backups:manage
		// or, for a restore or a test restore, backups:restore; the service
		// checks which.
		{http.MethodGet, "/backups", admin.PermBackupsRead, h.adminBackupOverview},
		{http.MethodGet, "/backups/operations", admin.PermBackupsRead, h.adminListBackupOperations},
		{http.MethodPost, "/backups/operations", admin.PermBackupsManage, h.adminStartBackupOperation},
		{http.MethodGet, "/backups/operations/{operationID}", admin.PermBackupsRead, h.adminGetBackupOperation},
		{http.MethodPost, "/backups/operations/{operationID}/cancel", admin.PermBackupsRead, h.adminCancelBackupOperation},
		{http.MethodPost, "/backups/restores", admin.PermBackupsRestore, h.adminStartRestore},
		{http.MethodPost, "/backups/verifications", admin.PermBackupsRestore, h.adminStartVerify},
		{http.MethodPost, "/backups/destinations", admin.PermBackupsManage, h.adminCreateBackupDestination},
		{http.MethodPut, "/backups/destinations/{destinationID}", admin.PermBackupsManage, h.adminUpdateBackupDestination},
		{http.MethodDelete, "/backups/destinations/{destinationID}", admin.PermBackupsManage, h.adminDeleteBackupDestination},
		{http.MethodPut, "/backups/settings", admin.PermBackupsManage, h.adminSaveBackupSettings},

		// The System page (ADR-0044): read only.
		{http.MethodGet, "/system", sysinfo.PermRead, h.adminSystem},
		{http.MethodGet, "/system/metrics", sysinfo.PermRead, h.adminSystemMetrics},
		{http.MethodGet, "/system/app-metrics", sysinfo.PermRead, h.adminSystemAppMetrics},
	}
}

// ResellerRoute is one of the reseller's own endpoints and what an API key
// needs to use it.
type ResellerRoute struct {
	Method  string
	Pattern string // relative to /api/v1/reseller
	// KeyScope is the scope a reseller API key needs (ADR-0052). Empty: the
	// endpoint needs a session, no key can use it.
	KeyScope string
	handler  func(w http.ResponseWriter, r *http.Request) error
}

// resellerRoutes is the single table of the reseller's own endpoints: one
// that does not name a scope is closed to API keys.
func (h *handlers) resellerRoutes() []ResellerRoute {
	const (
		session   = ""
		read      = authctx.ScopeRead
		cardKeys  = reseller.ScopeCards
		customers = reseller.ScopeCustomers
	)
	return []ResellerRoute{
		{http.MethodGet, "/account", read, h.resellerMe},
		{http.MethodGet, "/business", read, h.resellerBusiness},
		{http.MethodGet, "/transactions", read, h.resellerTransactions},
		{http.MethodGet, "/plans", read, h.resellerPlans},
		{http.MethodGet, "/customers", read, h.resellerCustomers},
		{http.MethodPost, "/customers", customers, h.resellerInviteCustomer},
		{http.MethodGet, "/customers/{userID}", read, h.resellerGetCustomer},
		{http.MethodPost, "/customers/{userID}/subscriptions", customers, h.resellerSellTerm},
		{http.MethodGet, "/card-stats", read, h.resellerCardStats},
		{http.MethodGet, "/card-batches", read, h.resellerCardBatches},
		{http.MethodPost, "/card-batches", cardKeys, h.resellerBuyCards},
		{http.MethodGet, "/card-batches/{batchID}", read, h.resellerCardBatch},
		{http.MethodPost, "/card-batches/{batchID}/export", cardKeys, h.resellerExportCards},
		{http.MethodGet, "/cards", read, h.resellerCards},
		{http.MethodPost, "/cards/reset", session, h.resellerResetCard},
		{http.MethodPost, "/cards/{cardID}/reset", session, h.resellerResetCardByID},
		// Not idempotent: the answer holds a card number.
		{http.MethodPost, "/cards/{cardID}/reveal", session, h.resellerRevealCard},
		// API keys (ADR-0052). Making one is not idempotent: the answer
		// holds the key.
		{http.MethodGet, "/api-keys", session, h.resellerAPIAccess},
		{http.MethodPost, "/api-keys", session, h.resellerCreateKey},
		{http.MethodPost, "/api-keys/{keyID}/revoke", session, h.resellerRevokeKey},
	}
}

// ResellerRoutes lists the reseller's own endpoints (for tests and docs).
func ResellerRoutes() []ResellerRoute {
	return (&handlers{}).resellerRoutes()
}

// idempotentRoutes are the endpoints that honour Idempotency-Key: every POST
// that creates a resource or adds time or capacity. Keyed by method and full
// route pattern.
var idempotentRoutes = map[string]bool{
	"POST /api/v1/devices":                                     true,
	"POST /api/v1/admin/users":                                 true,
	"POST /api/v1/profile/passkeys":                            true,
	"POST /api/v1/devices/{deviceID}/keys":                     true,
	"POST /api/v1/admin/plans":                                 true,
	"POST /api/v1/admin/subscriptions":                         true,
	"POST /api/v1/admin/subscriptions/{subscriptionID}/extend": true,
	"POST /api/v1/admin/nodes":                                 true,
	"POST /api/v1/vpn/connect":                                 true,
	"POST /api/v1/payments":                                    true,
	"POST /api/v1/wallet/topups":                               true,
	"POST /api/v1/wallet/purchases":                            true,
	"POST /api/v1/wallet/plan-changes":                         true,
	"POST /api/v1/admin/users/{userID}/wallet/topups":          true,
	"POST /api/v1/admin/users/{userID}/wallet/adjust":          true,
	"POST /api/v1/cards/redeem":                                true,
	"POST /api/v1/reseller/customers":                          true,
	"POST /api/v1/reseller/customers/{userID}/subscriptions":   true,
	"POST /api/v1/admin/payments":                              true,
	"POST /api/v1/admin/payments/{paymentID}/refund":           true,
	"POST /api/v1/admin/resellers":                             true,
	"POST /api/v1/admin/resellers/{resellerID}/credit":         true,
	"POST /api/v1/admin/resellers/{resellerID}/adjust":         true,
	"POST /api/v1/admin/backups/operations":                    true,
	"POST /api/v1/admin/backups/destinations":                  true,
	// Not POST .../enrolment-token, POST /admin/nodes/setup, POST
	// .../setup-command, POST /admin/card-batches, POST
	// /reseller/card-batches, POST .../card-batches/{batchID}/export, POST
	// /admin/cards/{cardID}/reveal, POST /reseller/cards/{cardID}/reveal,
	// POST /reseller/api-keys or POST /cards/activate: their responses hold
	// secrets (an enrolment token, card numbers, an API key, session tokens)
	// that must never be stored. A batch that a reseller pays for takes a
	// reference instead (ADR-0052, ADR-0057). Not POST /admin/backups/restores or
	// /admin/backups/verifications: they are confirmed with a one-time
	// authenticator code, so a retry needs a new code anyway.
}

// IdempotentRoutes lists the endpoints that honour Idempotency-Key (for
// tests and docs).
func IdempotentRoutes() map[string]bool {
	out := make(map[string]bool, len(idempotentRoutes))
	for k, v := range idempotentRoutes {
		out[k] = v
	}
	return out
}

// AdminRoutes lists the administrative endpoints (for tests and docs).
func AdminRoutes() []AdminRoute {
	return (&handlers{}).adminRoutes()
}

// Mount registers every /api/v1 endpoint on r.
func Mount(r chi.Router, d Deps) {
	if d.Now == nil {
		d.Now = time.Now
	}
	h := &handlers{d}
	requireAuth := RequireAuth(d.Auth, d.Log)
	// idem applies the Idempotency-Key contract to a route listed in
	// idempotentRoutes (pattern is the full route pattern).
	idem := func(method, pattern string, hf http.HandlerFunc) http.Handler {
		if !idempotentRoutes[method+" "+pattern] || d.Idempotency == nil {
			return hf
		}
		return d.Idempotency.Middleware(d.Log)(hf)
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Route("/auth", func(r chi.Router) {
			r.Post("/register", h.wrap(h.register))
			r.Post("/login", h.wrap(h.login))
			r.Post("/mfa/verify", h.wrap(h.verifyMFA))
			r.Post("/refresh", h.wrap(h.refresh))
			r.Post("/verify-email", h.wrap(h.verifyEmail))
			r.Post("/forgot-password", h.wrap(h.forgotPassword))
			r.Post("/reset-password", h.wrap(h.resetPassword))
			r.Post("/email-code", h.wrap(h.requestLoginCode))
			r.Post("/email-code/verify", h.wrap(h.verifyLoginCode))
			r.Post("/identify", h.wrap(h.identify))
			r.Post("/verify-email/code", h.wrap(h.verifyEmailCode))
			r.Post("/reset-password/code", h.wrap(h.resetPasswordCode))
			r.Post("/resend-code", h.wrap(h.resendCode))
			r.Post("/passkey/options", h.wrap(h.passkeyLoginOptions))
			r.Post("/passkey/verify", h.wrap(h.passkeyLoginVerify))
			r.With(requireAuth).Post("/logout", h.wrap(h.logout))
			r.With(requireAuth).Post("/resend-verification", h.wrap(h.resendVerification))
		})

		r.Group(func(r chi.Router) {
			r.Use(requireAuth)
			r.Get("/profile", h.wrap(h.getProfile))
			r.Patch("/profile", h.wrap(h.updateProfile))
			r.Post("/profile/password", h.wrap(h.changePassword))
			r.Post("/profile/delete", h.wrap(h.deleteAccount))
			r.Get("/profile/prices", h.wrap(h.myPrices))
			r.Get("/profile/sessions", h.wrap(h.listSessions))
			r.Delete("/profile/sessions/{sessionID}", h.wrap(h.revokeSession))
			r.Get("/profile/2fa", h.wrap(h.mfaStatus))
			r.Post("/profile/2fa/setup", h.wrap(h.mfaSetup))
			r.Post("/profile/2fa/enable", h.wrap(h.mfaEnable))
			r.Post("/profile/2fa/disable", h.wrap(h.mfaDisable))
			r.Post("/profile/2fa/recovery-codes", h.wrap(h.mfaRegenerate))
			r.Get("/profile/passkeys", h.wrap(h.listPasskeys))
			r.Method(http.MethodPost, "/profile/passkeys", idem(http.MethodPost, "/api/v1/profile/passkeys", h.wrap(h.addPasskey)))
			r.Post("/profile/passkeys/options", h.wrap(h.passkeyRegistrationOptions))
			r.Patch("/profile/passkeys/{passkeyID}", h.wrap(h.renamePasskey))
			r.Post("/profile/passkeys/{passkeyID}/remove", h.wrap(h.removePasskey))

			r.Get("/subscriptions", h.wrap(h.listSubscriptions))
			r.Get("/subscriptions/current", h.wrap(h.currentSubscription))

			r.Get("/devices", h.wrap(h.listDevices))
			r.Method(http.MethodPost, "/devices", idem(http.MethodPost, "/api/v1/devices", h.wrap(h.registerDevice)))
			r.Get("/devices/{deviceID}", h.wrap(h.getDevice))
			r.Patch("/devices/{deviceID}", h.wrap(h.updateDevice))
			r.Delete("/devices/{deviceID}", h.wrap(h.revokeDevice))
			r.Method(http.MethodPost, "/devices/{deviceID}/keys", idem(http.MethodPost, "/api/v1/devices/{deviceID}/keys", h.wrap(h.rotateDeviceKey)))
			r.Get("/devices/{deviceID}/config", h.wrap(h.getDeviceConfig))
			r.Get("/devices/{deviceID}/connections", h.wrap(h.listDeviceConnections))
			// The fleet network profile (ADR-0048): owner only, rate
			// limited, ETag.
			r.Get("/devices/{deviceID}/network", h.wrap(h.getDeviceNetwork))

			r.Get("/vpn/servers", h.wrap(h.vpnServers))
			r.Method(http.MethodPost, "/vpn/connect", idem(http.MethodPost, "/api/v1/vpn/connect", h.wrap(h.vpnConnect)))
			r.Post("/vpn/disconnect", h.wrap(h.vpnDisconnect))
			r.Get("/vpn/connections", h.wrap(h.vpnListConnections))
			r.Get("/vpn/connections/{connectionID}", h.wrap(h.vpnGetConnection))
			r.Get("/vpn/sessions", h.wrap(h.vpnSessions))

			r.Method(http.MethodPost, "/payments", idem(http.MethodPost, "/api/v1/payments", h.wrap(h.checkout)))
			r.Get("/payments", h.wrap(h.listPayments))
			r.Get("/payments/{paymentID}", h.wrap(h.getPayment))
			r.Get("/invoices", h.wrap(h.listInvoices))
			r.Get("/invoices/{invoiceID}", h.wrap(h.getInvoice))
			r.Get("/transactions", h.wrap(h.listTransactions))
			// The caller's prepaid wallet (ADR-0054).
			r.Get("/wallet", h.wrap(h.getWallet))
			r.Get("/wallet/transactions", h.wrap(h.listWalletTransactions))
			r.Get("/wallet/auto-renew", h.wrap(h.getAutoRenew))
			r.Put("/wallet/auto-renew", h.wrap(h.setAutoRenew))
			r.Get("/wallet/topups", h.wrap(h.listWalletTopups))
			r.Method(http.MethodPost, "/wallet/topups", idem(http.MethodPost, "/api/v1/wallet/topups", h.wrap(h.submitWalletTopup)))
			r.Post("/wallet/topups/{topupID}/cancel", h.wrap(h.cancelWalletTopup))
			r.Method(http.MethodPost, "/wallet/purchases", idem(http.MethodPost, "/api/v1/wallet/purchases", h.wrap(h.buyWithWallet)))
			r.Get("/wallet/plan-changes", h.wrap(h.listPlanChanges))
			r.Method(http.MethodPost, "/wallet/plan-changes", idem(http.MethodPost, "/api/v1/wallet/plan-changes", h.wrap(h.changePlan)))
			r.Delete("/wallet/plan-changes", h.wrap(h.cancelPlanChange))
			r.Method(http.MethodPost, "/cards/redeem", idem(http.MethodPost, "/api/v1/cards/redeem", h.wrap(h.redeemCard)))
			r.Get("/usage", h.wrap(h.ownUsage))
			r.Get("/notifications", h.wrap(h.listNotifications))
			r.Patch("/notifications/{notificationID}", h.wrap(h.markNotification))
		})

		// The mobile apps' supported builds, links, texts and pages: public.
		r.Get("/app/config", h.wrap(h.appConfig))
		r.Get("/app/pages/{page}", h.wrap(h.appPage))

		// Payment provider webhooks: unauthenticated, verified by the
		// provider adapter's signature check.
		r.Post("/payments/webhooks/{provider}", h.wrap(h.paymentWebhook))

		// The reseller's own endpoints: authorised by the caller's
		// reseller record. Two-factor authentication is optional for
		// resellers (ADR-0046), unlike staff (the /admin group below). An
		// API key works where resellerRoutes names a scope (ADR-0052).
		r.Route("/reseller", func(r chi.Router) {
			r.Use(RequireAuthOrKey(d.Auth, d.Reseller, d.Log))
			for _, rr := range h.resellerRoutes() {
				r.With(requireKeyScope(rr.KeyScope, d.Log)).Method(rr.Method, rr.Pattern,
					idem(rr.Method, "/api/v1/reseller"+rr.Pattern, h.wrap(rr.handler)))
			}
		})

		// Scratch card activation (ADR-0031): no account needed; the
		// answer signs the device in. Not idempotent: the answer holds
		// tokens, which must never be stored.
		r.Post("/cards/activate", h.wrap(h.activateCard))

		// Public catalogue.
		r.Get("/plans", h.wrap(h.catalogue))

		// The server being set up as a node (ADR-0030): the script is
		// public; the manifest and the Agent release need the node's
		// enrolment token as a bearer token.
		r.Route("/node-setup", func(r chi.Router) {
			r.Get("/script", h.wrap(h.nodeSetupScript))
			r.Get("/manifest", h.wrap(h.nodeSetupManifest))
			r.Get("/files/{name}", h.wrap(h.nodeSetupFile))
		})

		r.Route("/admin", func(r chi.Router) {
			r.Use(requireAuth, RequireMFA(d.Log))
			for _, ar := range h.adminRoutes() {
				r.With(RequirePermission(ar.Permission, d.Log)).Method(ar.Method, ar.Pattern,
					idem(ar.Method, "/api/v1/admin"+ar.Pattern, h.wrap(ar.handler)))
			}
		})
	})
}
