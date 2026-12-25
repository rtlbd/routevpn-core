package v1

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// --- views ----------------------------------------------------------------------

type obfuscationParam struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type clientConfigView struct {
	Address             string             `json:"address"`
	DNS                 []string           `json:"dns"`
	MTU                 int                `json:"mtu"`
	Obfuscation         []obfuscationParam `json:"obfuscation"`
	ServerPublicKey     string             `json:"server_public_key"`
	Endpoint            string             `json:"endpoint"`
	AllowedIPs          []string           `json:"allowed_ips"`
	PersistentKeepalive int                `json:"persistent_keepalive"`
	Text                string             `json:"text"`
}

func newClientConfigView(c *vpn.ClientConfig) *clientConfigView {
	if c == nil {
		return nil
	}
	ob := make([]obfuscationParam, len(c.Obfuscation))
	for i, p := range c.Obfuscation {
		ob[i] = obfuscationParam{p.Key, p.Value}
	}
	dns := c.DNS
	if dns == nil {
		dns = []string{}
	}
	return &clientConfigView{Address: c.Address, DNS: dns, MTU: c.MTU, Obfuscation: ob, ServerPublicKey: c.ServerPublicKey,
		Endpoint: c.Endpoint, AllowedIPs: c.AllowedIPs, PersistentKeepalive: c.PersistentKeepalive, Text: c.Text}
}

// connectionView is a peer as its owner sees it.
type connectionView struct {
	ID          uuid.UUID               `json:"id"`
	DeviceID    uuid.UUID               `json:"device_id"`
	Status      provisioning.PeerStatus `json:"status"`
	Address     string                  `json:"address"`
	AddressV6   *string                 `json:"address_v6"`
	Server      *serverRefView          `json:"server,omitempty"`
	CreatedAt   time.Time               `json:"created_at"`
	ActivatedAt *time.Time              `json:"activated_at"`
	RevokedAt   *time.Time              `json:"revoked_at"`
	Config      *clientConfigView       `json:"config"`
}

type serverRefView struct {
	RegionCode  string `json:"region_code"`
	CountryCode string `json:"country_code"`
	City        string `json:"city"`
}

func newConnectionView(p *provisioning.Peer) connectionView {
	return connectionView{ID: p.ID, DeviceID: p.DeviceID, Status: p.Status, Address: p.Address.String(), AddressV6: addressV6(p),
		CreatedAt: p.CreatedAt, ActivatedAt: p.ActivatedAt, RevokedAt: p.RevokedAt}
}

func addressV6(p *provisioning.Peer) *string {
	if p.AddressV6 == nil {
		return nil
	}
	s := p.AddressV6.String()
	return &s
}

func newConnectionDetailView(c *vpn.Connection) connectionView {
	v := newConnectionView(c.Peer)
	v.Server = &serverRefView{RegionCode: c.Node.RegionCode, CountryCode: c.Node.CountryCode, City: c.Node.City}
	v.Config = newClientConfigView(c.Config)
	return v
}

// networkProfileView is a device's fleet network profile (ADR-0048): no
// private key, no node ID.
type networkProfileView struct {
	DeviceID            uuid.UUID           `json:"device_id"`
	Address             string              `json:"address"`
	AddressV6           *string             `json:"address_v6"`
	DNS                 []string            `json:"dns"`
	MTU                 int                 `json:"mtu"`
	PersistentKeepalive int                 `json:"persistent_keepalive"`
	AllowedIPs          []string            `json:"allowed_ips"`
	ExpiresAt           time.Time           `json:"expires_at"`
	Servers             []networkServerView `json:"servers"`
}

type networkServerView struct {
	RegionCode      string             `json:"region_code"`
	CountryCode     string             `json:"country_code"`
	City            string             `json:"city"`
	Endpoint        string             `json:"endpoint"`
	ServerPublicKey string             `json:"server_public_key"`
	Obfuscation     []obfuscationParam `json:"obfuscation"`
}

func newNetworkProfileView(deviceID uuid.UUID, p *vpn.Profile) networkProfileView {
	v := networkProfileView{DeviceID: deviceID, Address: p.Address, DNS: p.DNS, MTU: p.MTU, PersistentKeepalive: p.PersistentKeepalive,
		AllowedIPs: p.AllowedIPs, ExpiresAt: p.ExpiresAt, Servers: make([]networkServerView, len(p.Nodes))}
	if p.AddressV6 != "" {
		a := p.AddressV6
		v.AddressV6 = &a
	}
	if v.DNS == nil {
		v.DNS = []string{}
	}
	for i, n := range p.Nodes {
		ob := make([]obfuscationParam, len(n.Obfuscation))
		for j, o := range n.Obfuscation {
			ob[j] = obfuscationParam{o.Key, o.Value}
		}
		v.Servers[i] = networkServerView{RegionCode: n.RegionCode, CountryCode: n.CountryCode, City: n.City, Endpoint: n.Endpoint,
			ServerPublicKey: n.ServerPublicKey, Obfuscation: ob}
	}
	return v
}

type adminPeerView struct {
	ID                uuid.UUID               `json:"id"`
	UserID            uuid.UUID               `json:"user_id"`
	DeviceID          uuid.UUID               `json:"device_id"`
	DeviceKeyID       uuid.UUID               `json:"device_key_id"`
	NodeID            uuid.UUID               `json:"node_id"`
	EngineID          string                  `json:"engine_id"`
	Scope             string                  `json:"scope"`
	Address           string                  `json:"address"`
	AddressV6         *string                 `json:"address_v6"`
	Status            provisioning.PeerStatus `json:"status"`
	Generation        int64                   `json:"generation"`
	AppliedGeneration int64                   `json:"applied_generation"`
	RevokeReason      *string                 `json:"revoke_reason"`
	LastError         *string                 `json:"last_error"`
	CreatedAt         time.Time               `json:"created_at"`
	UpdatedAt         time.Time               `json:"updated_at"`
	ActivatedAt       *time.Time              `json:"activated_at"`
	RevokeRequestedAt *time.Time              `json:"revoke_requested_at"`
	RevokedAt         *time.Time              `json:"revoked_at"`
}

func newAdminPeerView(p *provisioning.Peer) adminPeerView {
	return adminPeerView{ID: p.ID, UserID: p.UserID, DeviceID: p.DeviceID, DeviceKeyID: p.DeviceKeyID, NodeID: p.NodeID,
		EngineID: p.EngineID, Scope: p.Scope, Address: p.Address.String(), AddressV6: addressV6(p), Status: p.Status, Generation: p.Generation, AppliedGeneration: p.AppliedGeneration,
		RevokeReason: p.RevokeReason, LastError: p.LastError, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		ActivatedAt: p.ActivatedAt, RevokeRequestedAt: p.RevokeRequestedAt, RevokedAt: p.RevokedAt}
}

type peerEventView struct {
	Event      string    `json:"event"`
	FromStatus *string   `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	Generation int64     `json:"generation"`
	Detail     *string   `json:"detail"`
	CreatedAt  time.Time `json:"created_at"`
}

type vpnSessionView struct {
	ID              uuid.UUID       `json:"id"`
	PeerID          uuid.UUID       `json:"connection_id"`
	DeviceID        uuid.UUID       `json:"device_id"`
	Status          sessions.Status `json:"status"`
	StartedAt       time.Time       `json:"started_at"`
	LastHandshakeAt time.Time       `json:"last_handshake_at"`
	EndedAt         *time.Time      `json:"ended_at"`
	EndReason       *string         `json:"end_reason"`
	// Where the device connected from, latest and first, as its node
	// reported it (ADR-0058).
	IP           *string `json:"ip"`
	Country      *string `json:"country"`
	FirstIP      *string `json:"first_ip"`
	FirstCountry *string `json:"first_country"`
}

func newVPNSessionView(s *sessions.Session, now time.Time) vpnSessionView {
	return vpnSessionView{ID: s.ID, PeerID: s.PeerID, DeviceID: s.DeviceID, Status: s.StatusAt(now), StartedAt: s.StartedAt,
		LastHandshakeAt: s.LastHandshakeAt, EndedAt: s.EndedAt, EndReason: s.EndReason,
		IP: s.LastIP, Country: s.LastCountry, FirstIP: s.FirstIP, FirstCountry: s.FirstCountry}
}

type adminVPNSessionView struct {
	vpnSessionView
	UserID     uuid.UUID `json:"user_id"`
	NodeID     uuid.UUID `json:"node_id"`
	UserKind   string    `json:"user_kind"`
	UserEmail  *string   `json:"user_email"`
	DeviceName *string   `json:"device_name"`
}

type poolView struct {
	NodeID        uuid.UUID `json:"node_id"`
	EngineID      string    `json:"engine_id"`
	CIDR          string    `json:"cidr"`
	Family        int       `json:"family"`
	ServerAddress string    `json:"server_address"`
	Size          int64     `json:"size"`
	Live          int64     `json:"live"`
	Quarantined   int64     `json:"quarantined"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func newPoolView(v *vpn.PoolView) poolView {
	return poolView{NodeID: v.Pool.NodeID, EngineID: v.Pool.EngineID, CIDR: v.Pool.Prefix.String(), Family: v.Pool.Family,
		ServerAddress: v.Pool.ServerAddress().String(), Size: v.Pool.Size(), Live: v.Live, Quarantined: v.Quarantined,
		CreatedAt: v.Pool.CreatedAt, UpdatedAt: v.Pool.UpdatedAt}
}

// --- client handlers --------------------------------------------------------------

func (h *handlers) vpnConnect(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		DeviceID    string  `json:"device_id"`
		RegionCode  string  `json:"region_code"`
		CountryCode string  `json:"country_code"`
		Scope       *string `json:"scope"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	deviceID, err := uuid.Parse(req.DeviceID)
	if err != nil || len(req.DeviceID) != 36 {
		return validation("device_id", "must be a UUID")
	}
	if len(req.RegionCode) > 64 {
		return validation("region_code", "is too long")
	}
	if len(req.CountryCode) > 8 {
		return validation("country_code", "is too long")
	}
	scope := vpn.ConnectAuto
	if req.Scope != nil {
		if *req.Scope != vpn.ConnectSession && *req.Scope != vpn.ConnectFleet {
			return validation("scope", "must be session or fleet")
		}
		scope = *req.Scope
	}
	// The request's origin (address, through a node or not, and the
	// location Cloudflare reported) is in the context (internal/origin,
	// resolved by the API's middleware): it steers an auto placement
	// (ADR-0040) and is recorded on the device and in its connect history
	// (ADR-0049). Never log it.
	target := vpn.Target{Region: req.RegionCode, Country: req.CountryCode}
	peer, created, err := h.VPN.ConnectTo(r.Context(), p, deviceID, target, scope)
	if err != nil {
		return err
	}
	conn, err := h.VPN.GetConnection(r.Context(), p, peer.ID)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	w.Header().Set("Location", "/api/v1/vpn/connections/"+peer.ID.String())
	return writeData(w, r, status, newConnectionDetailView(conn))
}

// getDeviceNetwork answers GET /devices/{deviceID}/network: the caller's
// device's fleet profile with its ETag, or 304 when If-None-Match matches.
// No cache may keep it (Cache-Control: private, no-store; it differs per
// account: Vary: Authorization): the app stores the profile itself and
// revalidates it explicitly. Nothing of it is logged.
func (h *handlers) getDeviceNetwork(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "deviceID", "device ID")
	if err != nil {
		return err
	}
	inm := r.Header.Get("If-None-Match")
	prof, notModified, err := h.VPN.RequestProfile(r.Context(), p, id, func(tag string) bool { return httpx.ETagMatches(inm, tag) })
	if err != nil {
		return err
	}
	w.Header().Set("ETag", prof.ETag)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Authorization")
	if notModified {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	return writeData(w, r, http.StatusOK, newNetworkProfileView(id, prof))
}

func (h *handlers) vpnDisconnect(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	deviceID, err := uuid.Parse(req.DeviceID)
	if err != nil || len(req.DeviceID) != 36 {
		return validation("device_id", "must be a UUID")
	}
	if _, err := h.VPN.Disconnect(r.Context(), p, deviceID); err != nil {
		return err
	}
	return noContent(w)
}

func (h *handlers) vpnListConnections(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	all := false
	switch r.URL.Query().Get("status") {
	case "", "live":
	case "all":
		all = true
	default:
		return validation("status", "must be live or all")
	}
	list, err := h.VPN.ListConnections(r.Context(), p, all)
	if err != nil {
		return err
	}
	out := make([]connectionView, len(list))
	for i, peer := range list {
		out[i] = newConnectionView(peer)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) vpnGetConnection(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "connectionID", "connection ID")
	if err != nil {
		return err
	}
	conn, err := h.VPN.GetConnection(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newConnectionDetailView(conn))
}

func (h *handlers) vpnServers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.VPN.Servers(r.Context(), p)
	if err != nil {
		return err
	}
	type serverView struct {
		RegionCode  string   `json:"region_code"`
		CountryCode string   `json:"country_code"`
		Cities      []string `json:"cities"`
		Load        string   `json:"load"`
		Allowed     bool     `json:"allowed"`
	}
	out := make([]serverView, len(list))
	for i, s := range list {
		out[i] = serverView{s.RegionCode, s.CountryCode, s.Cities, s.Load, s.Allowed}
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) vpnSessions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	list, err := h.VPN.Sessions(r.Context(), p)
	if err != nil {
		return err
	}
	now := h.Now()
	out := make([]vpnSessionView, len(list))
	for i, s := range list {
		out[i] = newVPNSessionView(s, now)
	}
	return writeData(w, r, http.StatusOK, out)
}

// --- admin handlers -----------------------------------------------------------------

func optionalUUID(r *http.Request, name string, fc *fieldCheck) uuid.UUID {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		*fc = append(*fc, httpx.FieldError{Field: name, Reason: "must be a UUID"})
		return uuid.Nil
	}
	return id
}

func listLimit(r *http.Request, max int, fc *fieldCheck) int {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return max
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > max {
		*fc = append(*fc, httpx.FieldError{Field: "limit", Reason: "must be an integer between 1 and " + strconv.Itoa(max)})
	}
	return n
}

func (h *handlers) adminListPeers(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := provisioning.PeerFilter{
		UserID: optionalUUID(r, "user_id", &fc), DeviceID: optionalUUID(r, "device_id", &fc), NodeID: optionalUUID(r, "node_id", &fc),
		Limit: listLimit(r, provisioning.MaxPeersListed, &fc),
	}
	switch r.URL.Query().Get("status") {
	case "", "all":
	case "live":
		f.LiveOnly = true
	default:
		fc = append(fc, httpx.FieldError{Field: "status", Reason: "must be live or all"})
	}
	switch sc := r.URL.Query().Get("scope"); sc {
	case "":
	case provisioning.ScopeSession, provisioning.ScopeFleet:
		f.Scope = sc
	default:
		fc = append(fc, httpx.FieldError{Field: "scope", Reason: "must be session or fleet"})
	}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.VPN.AdminPeers(r.Context(), p, f)
	if err != nil {
		return err
	}
	out := make([]adminPeerView, len(list))
	for i, peer := range list {
		out[i] = newAdminPeerView(peer)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminGetPeer(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "peerID", "peer ID")
	if err != nil {
		return err
	}
	peer, events, err := h.VPN.AdminPeer(r.Context(), p, id)
	if err != nil {
		return err
	}
	ev := make([]peerEventView, len(events))
	for i, e := range events {
		ev[i] = peerEventView{e.Event, e.FromStatus, e.ToStatus, e.Generation, e.Detail, e.CreatedAt}
	}
	return writeData(w, r, http.StatusOK, struct {
		adminPeerView
		Events []peerEventView `json:"events"`
	}{newAdminPeerView(peer), ev})
}

func (h *handlers) adminRevokePeer(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "peerID", "peer ID")
	if err != nil {
		return err
	}
	peer, err := h.VPN.AdminRevoke(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newAdminPeerView(peer))
}

func (h *handlers) adminListVPNSessions(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var fc fieldCheck
	f := sessions.Filter{UserID: optionalUUID(r, "user_id", &fc), DeviceID: optionalUUID(r, "device_id", &fc),
		NodeID: optionalUUID(r, "node_id", &fc), PeerID: optionalUUID(r, "connection_id", &fc), Limit: listLimit(r, sessions.MaxListed, &fc)}
	if q := r.URL.Query(); q.Has("email") {
		f.Email = q.Get("email")
		if n := utf8.RuneCountInString(f.Email); n < 1 || n > 320 || !utf8.ValidString(f.Email) || strings.ContainsRune(f.Email, 0) {
			fc = append(fc, httpx.FieldError{Field: "email", Reason: "must be 1-320 characters of valid UTF-8"})
		}
	}
	switch r.URL.Query().Get("open") {
	case "", "false":
	case "true":
		f.OpenOnly = true
	default:
		fc = append(fc, httpx.FieldError{Field: "open", Reason: "must be true or false"})
	}
	if err := fc.err(); err != nil {
		return err
	}
	list, err := h.VPN.AdminSessions(r.Context(), p, f)
	if err != nil {
		return err
	}
	now := h.Now()
	out := make([]adminVPNSessionView, len(list))
	for i, s := range list {
		out[i] = adminVPNSessionView{vpnSessionView: newVPNSessionView(&s.Session, now), UserID: s.UserID, NodeID: s.NodeID,
			UserKind: s.UserKind, UserEmail: s.UserEmail, DeviceName: s.DeviceName}
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminGetNodePool(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	v, err := h.VPN.AdminPool(r.Context(), p, id)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPoolView(v))
}

func (h *handlers) adminSetNodePool(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	var req struct {
		CIDR string `json:"cidr"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("cidr", req.CIDR, 64)
	if err := fc.err(); err != nil {
		return err
	}
	v, err := h.VPN.AdminSetPool(r.Context(), p, id, req.CIDR)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPoolView(v))
}

func (h *handlers) adminListNodePools(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	list, err := h.VPN.AdminPools(r.Context(), p, id)
	if err != nil {
		return err
	}
	out := make([]poolView, len(list))
	for i, v := range list {
		out[i] = newPoolView(v)
	}
	return writeData(w, r, http.StatusOK, out)
}

// enginePoolParams reads {engineID} and {family} ("ipv4" or "ipv6"); an
// unknown engine ID or family is a missing resource.
func enginePoolParams(r *http.Request) (string, int, error) {
	engineID := chiURLParam(r, "engineID")
	if !nodes.ValidEngineID(engineID) {
		return "", 0, httpx.ErrNotFound()
	}
	switch chiURLParam(r, "family") {
	case "ipv4":
		return engineID, ipam.IPv4, nil
	case "ipv6":
		return engineID, ipam.IPv6, nil
	}
	return "", 0, httpx.ErrNotFound()
}

func (h *handlers) adminSetEnginePool(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	engineID, family, err := enginePoolParams(r)
	if err != nil {
		return err
	}
	var req struct {
		CIDR string `json:"cidr"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("cidr", req.CIDR, 64)
	if err := fc.err(); err != nil {
		return err
	}
	v, err := h.VPN.AdminSetEnginePool(r.Context(), p, id, engineID, family, req.CIDR)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newPoolView(v))
}

func (h *handlers) adminDeleteEnginePool(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	engineID, family, err := enginePoolParams(r)
	if err != nil {
		return err
	}
	if err := h.VPN.AdminDeleteEnginePool(r.Context(), p, id, engineID, family); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *handlers) adminReconcileNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	if err := h.VPN.AdminReconcile(r.Context(), p, id); err != nil {
		return err
	}
	return writeData(w, r, http.StatusAccepted, struct {
		NodeID uuid.UUID `json:"node_id"`
		Queued bool      `json:"queued"`
	}{id, true})
}

type fleetPoolView struct {
	Family      int    `json:"family"`
	CIDR        string `json:"cidr"`
	Capacity    int64  `json:"capacity"`
	Live        int64  `json:"live"`
	Quarantined int64  `json:"quarantined"`
}

type fleetInstallationsView struct {
	Provisioning int64 `json:"provisioning"`
	Active       int64 `json:"active"`
	Revoking     int64 `json:"revoking"`
}

type fleetOverviewView struct {
	Mode             string                 `json:"mode"`
	Pools            []fleetPoolView        `json:"pools"`
	EligibleNodes    int                    `json:"eligible_nodes"`
	Installations    fleetInstallationsView `json:"installations"`
	Missing          *int64                 `json:"missing"`
	CoverageGap      *int64                 `json:"coverage_gap"`
	CoverageAt       *time.Time             `json:"coverage_measured_at"`
	RenewalLate      int64                  `json:"renewal_late"`
	KeySharedDevices int                    `json:"key_shared_devices"`
}

func (h *handlers) adminGetVPNFleet(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	o, err := h.VPN.AdminFleet(r.Context(), p)
	if err != nil {
		return err
	}
	v := fleetOverviewView{Mode: o.Mode, Pools: make([]fleetPoolView, len(o.Pools)), EligibleNodes: o.EligibleNodes,
		Installations: fleetInstallationsView{Provisioning: o.Installations[provisioning.PeerProvisioning],
			Active: o.Installations[provisioning.PeerActive], Revoking: o.Installations[provisioning.PeerRevoking]},
		Missing: o.Missing, CoverageGap: o.CoverageGap, CoverageAt: o.CoverageMeasuredAt, RenewalLate: o.RenewalLate, KeySharedDevices: o.KeySharedDevices}
	for i, pl := range o.Pools {
		v.Pools[i] = fleetPoolView{Family: pl.Family, CIDR: pl.Prefix.String(), Capacity: pl.Capacity, Live: pl.Live,
			Quarantined: pl.Quarantined}
	}
	return writeData(w, r, http.StatusOK, v)
}
