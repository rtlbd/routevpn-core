// Package api is the composition root of the RouteVPN Core REST API process:
// it wires configuration, infrastructure clients, middleware and domain
// modules together and manages the process lifecycle. Business logic never
// lives here.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/valkey-io/valkey-go"

	"github.com/rtlbd/routevpn-core/internal/admin"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
	"github.com/rtlbd/routevpn-core/internal/appinfo"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/backups"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/payments"
	"github.com/rtlbd/routevpn-core/internal/plans"
	"github.com/rtlbd/routevpn-core/internal/platform/buildinfo"
	"github.com/rtlbd/routevpn-core/internal/platform/cache"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/health"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx/middleware"
	"github.com/rtlbd/routevpn-core/internal/platform/idempotency"
	"github.com/rtlbd/routevpn-core/internal/platform/ops"
	"github.com/rtlbd/routevpn-core/internal/platform/promquery"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/server"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/reseller"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/sysinfo"
	"github.com/rtlbd/routevpn-core/internal/telemetry"
	"github.com/rtlbd/routevpn-core/internal/usage"
	"github.com/rtlbd/routevpn-core/internal/users"
	"github.com/rtlbd/routevpn-core/internal/vpn"
	"github.com/rtlbd/routevpn-core/internal/wallet"
	"github.com/rtlbd/routevpn-core/migrations"
)

// ServiceName identifies this process in logs, metrics and PostgreSQL.
const ServiceName = "routevpn-api"

// RouterDeps are the dependencies of the public router.
type RouterDeps struct {
	Log       *slog.Logger
	HTTP      config.HTTPConfig
	Metrics   *telemetry.HTTPMetrics
	Readiness *health.Readiness
	// Nodes are the nodes' public addresses, which tell a request through
	// a node apart (internal/origin, ADR-0049). nil: no request has a
	// location.
	Nodes origin.NodeSet
	// AuditLocation is AUDIT_RECORD_LOCATION: whether audit records carry
	// the client's location (hash version 2) or not (version 1).
	AuditLocation bool
	// V1 are the services behind /api/v1. Routes are always registered;
	// tests that only inspect routing may leave the services nil.
	V1 v1.Deps
}

// NewRouter builds the public HTTP handler. Every route registered here must
// be documented in api/openapi/openapi.yaml (enforced by TestOpenAPICoversRoutes).
func NewRouter(d RouterDeps) http.Handler {
	r := chi.NewRouter()
	r.Use(
		middleware.RequestID,
		middleware.ClientIP(d.HTTP.TrustedProxies),
		// The request's origin, once, before any handler or transaction
		// (ADR-0049 §1). Never logged.
		origin.Middleware(d.Nodes),
		auditLocation(d.AuditLocation),
		middleware.Observe(d.Log, d.Metrics),
		middleware.Recover(d.Log),
		middleware.SecurityHeaders(d.HTTP.HSTS),
		middleware.CORS(d.HTTP.CORSAllowedOrigin, d.Log),
		middleware.BodyLimit(d.HTTP.MaxBodyBytes, d.Log),
		middleware.Timeout(d.HTTP.RequestTimeout),
	)
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		httpx.WriteError(w, req, d.Log, httpx.ErrNotFound())
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		httpx.WriteError(w, req, d.Log, httpx.ErrMethodNotAllowed())
	})

	r.Method(http.MethodGet, "/healthz", health.LivenessHandler())
	r.Method(http.MethodGet, "/readyz", d.Readiness.Handler())

	// Versioned business API (docs/api/endpoint-reference.md).
	deps := d.V1
	if deps.Log == nil {
		deps.Log = d.Log
	}
	v1.Mount(r, deps)
	return r
}

// Run starts the API and blocks until ctx is cancelled and shutdown completes.
func Run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	ctx = audit.WithLocation(ctx, cfg.Audit.RecordLocation)
	info := buildinfo.Get()
	reg := telemetry.NewRegistry("api", info)

	pool, err := database.Connect(ctx, cfg, ServiceName, log)
	if err != nil {
		return err
	}
	defer pool.Close()
	telemetry.RegisterPoolCollector(reg, pool)

	schema, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		return err
	}

	vk, err := cache.Connect(ctx, cfg, ServiceName, log)
	if err != nil {
		return err
	}
	defer vk.Close()

	ready := health.NewReadiness(cfg.Readiness.CheckTimeout, log, reg)
	ready.Add("database", func(ctx context.Context) error { return database.Ping(ctx, pool) })
	ready.Add("schema", schema.Check)
	ready.Add("valkey", func(ctx context.Context) error { return cache.Ping(ctx, vk) })

	if err := checkFleetRanges(ctx, cfg, pool, log); err != nil {
		return err
	}

	identity, err := NewIdentity(cfg, pool, vk, reg, log)
	if err != nil {
		return err
	}

	// The nodes' public addresses, reloaded in the background for the
	// process's lifetime so that no request waits on DNS (ADR-0049 §1).
	// The loop stops with ctx, before the pool closes.
	nodeAddrs := vpn.NewNodeAddresses(vpn.NodeAddressOptions{Hosts: vpn.NodeHosts(pool)})
	addrsCtx, stopAddrs := context.WithCancel(ctx)
	addrsDone := make(chan struct{})
	go func() { defer close(addrsDone); nodeAddrs.Run(addrsCtx, log) }()
	defer func() { stopAddrs(); <-addrsDone }()

	public, err := server.Listen(server.Options{
		Name: "public",
		Addr: cfg.HTTP.Addr,
		Handler: NewRouter(RouterDeps{Log: log, HTTP: cfg.HTTP, Metrics: telemetry.NewHTTPMetrics(reg, "public"),
			Readiness: ready, Nodes: nodeAddrs, AuditLocation: cfg.Audit.RecordLocation, V1: identity}),
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
		ShutdownTimeout:   cfg.HTTP.ShutdownTimeout,
	}, log)
	if err != nil {
		return err
	}
	opsSrv, err := ops.Listen(cfg.Ops.Addr, log, reg, ready)
	if err != nil {
		return err
	}

	log.Info("routevpn api started",
		slog.String("env", string(cfg.Env)), slog.String("commit", info.Commit),
		slog.Int64("schema_version_required", schema.Expected()))
	// A node setup that is configured but cannot work (for example a gateway
	// name its certificate does not hold) is said once at start; the panel
	// shows the same reason when an administrator adds a node.
	if err := identity.NodeSetup.Problem(); err != nil {
		log.WarnContext(ctx, "node setup is unavailable", slog.String("reason", err.Error()))
	} else if err := identity.NodeSetup.FleetProblem(); err != nil {
		// Standard setups work; fleet ones need a newer Agent release.
		log.InfoContext(ctx, "fleet node setup is unavailable", slog.String("reason", err.Error()))
	}

	// The System page's process row (ADR-0044); stops with ctx, before the
	// pool closes.
	beatCtx, stopBeat := context.WithCancel(ctx)
	beatDone := make(chan struct{})
	go func() { defer close(beatDone); sysinfo.Heartbeat(beatCtx, pool, sysinfo.ComponentAPI, info, log) }()
	defer func() { stopBeat(); <-beatDone }()

	return runServers(ctx, log, ready, cfg.HTTP.DrainDelay, public, opsSrv)
}

// checkFleetRanges is the fleet start-up check (ADR-0048 decision 7, owner
// decision D1): it stores the IPv6 fleet range once (VPN_FLEET_IPV6_CIDR)
// and refuses to start when a fleet range overlaps NODE_SETUP_POOL_SUPERNET
// or a per-node pool of a 3x-ui node.
func checkFleetRanges(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) error {
	if err := ipam.EnsureFleetPools(ctx, pool, cfg.Fleet.IPv6); err != nil {
		return fmt.Errorf("VPN_FLEET_IPV6_CIDR: %w", err)
	}
	if err := ipam.CheckFleetOverlap(ctx, pool, cfg.NodeSetup.PoolSupernet); err != nil {
		return fmt.Errorf("fleet address ranges: %w", err)
	}
	attrs := []any{slog.String("mode", cfg.Fleet.Mode)}
	if cfg.Fleet.IPv6.IsValid() {
		attrs = append(attrs, slog.String("ipv6", cfg.Fleet.IPv6.String()))
	}
	log.InfoContext(ctx, "fleet installations", attrs...)
	return nil
}

// NewIdentity wires the identity modules (auth, users, admin, audit).
func NewIdentity(cfg config.Config, pool *pgxpool.Pool, vk valkey.Client, reg prometheus.Registerer, log *slog.Logger) (v1.Deps, error) {
	hasher, err := auth.NewHasher(cfg.Argon2)
	if err != nil {
		return v1.Deps{}, err
	}
	tokens, err := auth.NewTokenIssuer(cfg.Auth.SigningKey.Private(), cfg.Auth.PreviousPublicKeys, cfg.Auth.Issuer, cfg.Auth.AccessTokenTTL)
	if err != nil {
		return v1.Deps{}, err
	}
	box, err := auth.NewSecretBox(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return v1.Deps{}, err
	}
	adminSvc := admin.NewService(pool)
	rbac := adminSvc.Repo()
	usersSvc := users.NewService(pool, rbac, auth.Repository{}, rbac)
	limiter := ratelimit.New(vk, reg)
	subsSvc := subscriptions.NewService(pool, usersSvc, log, reg)
	// No payment provider is integrated yet (ADR-0020): customer checkout
	// answers payment_provider_unavailable; administrators record payments.
	providers, err := payments.NewRegistry()
	if err != nil {
		return v1.Deps{}, err
	}
	// Wallets and payments ask each other whether a reference was already
	// used (ADR-0054); the function keeps them from importing each other.
	walletSvc, err := wallet.NewService(wallet.Config{Pool: pool, Manager: usersSvc, Limiter: limiter,
		ManualPaymentExists: payments.ManualReferenceUsed, Registerer: reg})
	if err != nil {
		return v1.Deps{}, err
	}
	paymentsSvc, err := payments.NewService(pool, providers, subsSvc, usersSvc, walletSvc, limiter, log, reg)
	if err != nil {
		return v1.Deps{}, err
	}
	authSvc, err := auth.NewService(auth.Config{
		Pool: pool, Hasher: hasher, Tokens: tokens, SecretBox: box,
		Limiter:     limiter,
		Permissions: rbac, Roles: rbac, Accounts: usersSvc,
		RefreshTTL: cfg.Auth.RefreshTokenTTL, SessionMaxAge: cfg.Auth.SessionMaxAge,
		TOTPIssuer: cfg.Auth.TOTPIssuer, DefaultRole: admin.RoleCustomer, Log: log, Registerer: reg,
		// Accounts created by administrators can start on a plan (ADR-0045).
		Plans: planSales{subs: subsSvc, payments: paymentsSvc},
	})
	if err != nil {
		return v1.Deps{}, err
	}
	log.Info("access token signing key loaded", slog.String("kid", tokens.KeyID()),
		slog.Int("previous_keys", len(cfg.Auth.PreviousPublicKeys)))
	plansSvc := plans.NewService(pool)
	// Core-generated device keys are sealed under a key derived from the
	// same server secret (ADR-0034; re-sealed by admin rotate-totp-key).
	keySealer, err := devices.NewKeySealer(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return v1.Deps{}, fmt.Errorf("device key sealer: %w", err)
	}
	devicesSvc := devices.NewService(pool, usersSvc, limiter, reg, keySealer)
	// Account suspension and deletion revoke VPN access and end the
	// subscription in the same transaction; deletion also closes the wallet.
	usersSvc.AddLifecycleHook(subsSvc)
	usersSvc.AddLifecycleHook(devicesSvc)
	usersSvc.AddLifecycleHook(walletSvc)
	// The API manages nodes but never signs certificates: the issuing CA
	// key is held by the node gateway only.
	nodesSvc, err := nodes.NewService(pool, nodes.Options{Log: log, Registerer: reg})
	if err != nil {
		return v1.Deps{}, err
	}
	if err := ipam.ValidAutoSupernet(cfg.NodeSetup.PoolSupernet, ipam.AutoPrefixBits); err != nil {
		return v1.Deps{}, fmt.Errorf("NODE_SETUP_POOL_SUPERNET: %w", err)
	}
	sched, err := newScheduler(cfg.Scheduler, reg)
	if err != nil {
		return v1.Deps{}, err
	}
	log.Info("scheduler auto placement", slog.String("mode", string(sched.Mode())))
	vpnSvc := vpn.NewService(pool, sched, limiter, usersSvc, vpn.ClientSettings{
		DNS: cfg.VPNClient.DNS, MTU: cfg.VPNClient.MTU, PersistentKeepalive: cfg.VPNClient.PersistentKeepalive,
	}, devicesSvc).WithFleet(vpn.FleetSettings{FleetSettings: provisioning.FleetSettings{Mode: cfg.Fleet.Mode},
		MaxAddressesPerUser: cfg.Fleet.MaxAddressesPerUser}, reg)
	// Card numbers are hashed under a key derived from the TOTP
	// encryption key (ADR-0031): a copy of the database alone cannot
	// reveal unused cards.
	cardKey, err := cards.DeriveKey(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return v1.Deps{}, err
	}
	cardsSvc, err := cards.NewService(cards.Config{Pool: pool, Subs: subsSvc, Limiter: limiter, Log: log, Registerer: reg,
		Key: cardKey, Devices: devicesSvc, Sessions: authSvc, Roles: rbac, CustomerRole: admin.RoleCustomer, Accounts: usersSvc})
	if err != nil {
		return v1.Deps{}, err
	}
	resellerSvc := reseller.NewService(pool, subsSvc, cardsSvc, usersSvc, authSvc, rbac, limiter, log)
	usersSvc.AddLifecycleHook(resellerSvc)
	authSvc.AddPasswordResetHook(resellerSvc)
	// The API only reads usage; the node gateway records it.
	usageSvc, err := usage.NewService(pool, log, nil)
	if err != nil {
		return v1.Deps{}, err
	}
	backupBox, err := backups.NewSecretBox(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return v1.Deps{}, err
	}
	// The System page reads the schema version this build needs from the
	// embedded migrations, like the readiness check.
	schema, err := database.NewSchemaChecker(pool, migrations.FS)
	if err != nil {
		return v1.Deps{}, err
	}
	// Idempotency-Key requests are compared by a keyed hash: some bodies
	// hold a password (ADR-0045).
	idemKey, err := idempotency.DeriveKey(cfg.Auth.TOTPEncryptionKey)
	if err != nil {
		return v1.Deps{}, fmt.Errorf("idempotency key: %w", err)
	}
	idem, err := idempotency.NewStore(pool, idemKey)
	if err != nil {
		return v1.Deps{}, err
	}
	// The System page's application metrics come from Prometheus when
	// PROMETHEUS_URL is set.
	var prom *promquery.Client
	if cfg.Prometheus.URL != "" {
		if prom, err = promquery.New(promquery.Options{BaseURL: cfg.Prometheus.URL}); err != nil {
			return v1.Deps{}, fmt.Errorf("PROMETHEUS_URL: %w", err)
		}
	}
	system := sysinfo.NewService(sysinfo.Options{Pool: pool, Valkey: vk, SchemaLatest: schema.Expected(), Build: buildinfo.Get(), Log: log,
		Prometheus: prom})
	passkeys, err := auth.NewPasskeys(auth.PasskeysConfig{Auth: authSvc, Ceremonies: auth.NewValkeyCeremonies(vk), Cards: cardsSvc,
		RelyingParty: auth.RelyingParty{ID: cfg.WebAuthn.RPID, Name: cfg.WebAuthn.RPName, Origins: cfg.WebAuthn.RPOrigins}})
	if err != nil {
		return v1.Deps{}, err
	}
	resellerSvc.WithReauth(passkeys)
	walletSvc.WithReauth(passkeys)
	return v1.Deps{Passkeys: passkeys, System: system, Log: log, Auth: authSvc, Users: usersSvc, Admin: adminSvc, Audit: pool,
		Plans: plansSvc, Subscriptions: subsSvc, Devices: devicesSvc, Nodes: nodesSvc, VPN: vpnSvc,
		Engines:  engines.NewService(pool, log),
		Backups:  backups.NewManager(pool, backupBox, authSvc, log),
		AppInfo:  appinfo.NewService(pool, log),
		SiteURL:  siteURL(cfg.WebAuthn.RPOrigins),
		Payments: paymentsSvc, Wallet: walletSvc, Cards: cardsSvc, Reseller: resellerSvc, Usage: usageSvc, Pool: pool,
		Idempotency: idem,
		NodeSetup: v1.NodeSetup{PublicURL: cfg.NodeSetup.PublicURL, GatewayAddr: cfg.NodeSetup.GatewayAddr,
			GatewayServerName: cfg.NodeSetup.GatewayServerName, GatewayCertFile: cfg.NodeSetup.GatewayCertFile,
			CAFile: cfg.NodeSetup.CAFile, AgentDir: cfg.NodeSetup.AgentDir, PoolSupernet: cfg.NodeSetup.PoolSupernet},
		AppRelease: v1.AppRelease{AndroidMinVersionCode: cfg.AppRelease.AndroidMinVersionCode,
			AndroidLatestVersionCode: cfg.AppRelease.AndroidLatestVersionCode, AndroidUpdateURL: cfg.AppRelease.AndroidUpdateURL},
		WebCookieInsecure: cfg.Env == config.EnvDevelopment || cfg.Env == config.EnvTest}, nil
}

// siteURL is the first of the origins the dashboard is served from; the
// public pages live there too (ADR-0053).
func siteURL(origins []string) string {
	if len(origins) == 0 {
		return ""
	}
	return origins[0]
}

// newScheduler builds the scheduler that places VPN peers (ADR-0040) from
// SCHEDULER_*. The API is the only process that places peers. A zero
// SchedulerConfig (a Config not built by config.Load) means legacy mode
// with the default limits.
func newScheduler(c config.SchedulerConfig, reg prometheus.Registerer) (*scheduler.Scheduler, error) {
	mode := scheduler.ModeLegacy
	if c.AutoMode != "" {
		m, err := scheduler.ParseMode(c.AutoMode)
		if err != nil {
			return nil, fmt.Errorf("SCHEDULER_AUTO_MODE: %w", err)
		}
		mode = m
	}
	s, err := scheduler.NewWithOptions(scheduler.Options{Mode: mode, Registerer: reg, Limits: scheduler.Limits{
		CPUMax: c.CPUMax, MemoryMax: c.MemoryMax, UplinkMax: c.UplinkMax, NearBand: c.NearBand, MoveRTT: c.MoveRTT,
	}})
	if err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	return s, nil
}

// runServers serves public and ops until ctx is cancelled or one fails, then
// shuts down in order: mark not-ready, wait the drain delay so load balancers
// observe it, stop the public server (finishing in-flight requests), and
// finally stop the ops server so probes stay answerable throughout.
func runServers(ctx context.Context, log *slog.Logger, ready *health.Readiness, drain time.Duration, public, ops *server.Server) error {
	publicCtx, stopPublic := context.WithCancel(context.WithoutCancel(ctx))
	defer stopPublic()
	opsCtx, stopOps := context.WithCancel(context.WithoutCancel(ctx))
	defer stopOps()

	publicErr := make(chan error, 1)
	opsErr := make(chan error, 1)
	go func() { publicErr <- public.Serve(publicCtx) }()
	go func() { opsErr <- ops.Serve(opsCtx) }()

	var runErr error
	publicDone, opsDone := false, false
	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case runErr = <-publicErr:
		publicDone = true
	case runErr = <-opsErr:
		opsDone = true
	}

	ready.SetDraining()
	if drain > 0 && runErr == nil {
		log.Info("draining before shutdown", slog.Duration("delay", drain))
		time.Sleep(drain)
	}
	stopPublic()
	if !publicDone {
		runErr = errors.Join(runErr, <-publicErr)
	}
	stopOps()
	if !opsDone {
		runErr = errors.Join(runErr, <-opsErr)
	}
	if runErr == nil {
		log.Info("routevpn api stopped cleanly")
	}
	return runErr
}

// auditLocation sets AUDIT_RECORD_LOCATION on every request's context
// (audit.WithLocation): request contexts do not derive from Run's.
func auditLocation(on bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(audit.WithLocation(r.Context(), on)))
		})
	}
}
