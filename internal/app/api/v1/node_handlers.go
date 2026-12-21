package v1

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
)

// --- views ----------------------------------------------------------------------

type heartbeatView struct {
	ReceivedAt       time.Time          `json:"received_at"`
	EngineStatus     nodes.EngineStatus `json:"engine_status"`
	EngineMessage    *string            `json:"engine_message"`
	CPUPercent       float64            `json:"cpu_percent"`
	MemoryUsedBytes  int64              `json:"memory_used_bytes"`
	MemoryTotalBytes int64              `json:"memory_total_bytes"`
	RxBytesPerSecond int64              `json:"rx_bytes_per_second"`
	TxBytesPerSecond int64              `json:"tx_bytes_per_second"`
	ActivePeers      int                `json:"active_peers"`
	UptimeSeconds    int64              `json:"uptime_seconds"`
	RoundTripMs      *int               `json:"round_trip_ms"`
	// Host is the host's load, swap and disk; null when not reported.
	Host *hostMetricsView `json:"host"`
}

type hostMetricsView struct {
	Load1m         float64 `json:"load_1m"`
	Load5m         float64 `json:"load_5m"`
	Load15m        float64 `json:"load_15m"`
	SwapUsedBytes  int64   `json:"swap_used_bytes"`
	SwapTotalBytes int64   `json:"swap_total_bytes"`
	DiskUsedBytes  int64   `json:"disk_used_bytes"`
	DiskTotalBytes int64   `json:"disk_total_bytes"`
}

func newHeartbeatView(h nodes.HeartbeatSample) heartbeatView {
	v := heartbeatView{ReceivedAt: h.ReceivedAt, EngineStatus: h.EngineStatus, EngineMessage: h.EngineMessage,
		CPUPercent: h.CPUPercent, MemoryUsedBytes: h.MemoryUsedBytes, MemoryTotalBytes: h.MemoryTotalBytes,
		RxBytesPerSecond: h.RxBytesPerSec, TxBytesPerSecond: h.TxBytesPerSec, ActivePeers: h.ActivePeers,
		UptimeSeconds: h.UptimeSeconds, RoundTripMs: h.RoundTripMs}
	if m := h.Host; m != nil {
		v.Host = &hostMetricsView{Load1m: m.Load1, Load5m: m.Load5, Load15m: m.Load15, SwapUsedBytes: m.SwapUsedBytes,
			SwapTotalBytes: m.SwapTotalBytes, DiskUsedBytes: m.DiskUsedBytes, DiskTotalBytes: m.DiskTotalBytes}
	}
	return v
}

// nodeSystemView describes the node's host; unknown values are null.
type nodeSystemView struct {
	OSName        *string `json:"os_name"`
	KernelRelease *string `json:"kernel_release"`
	Architecture  *string `json:"architecture"`
	CPUModel      *string `json:"cpu_model"`
	CPUCores      *int    `json:"cpu_cores"`
	PanelVersion  *string `json:"panel_version"`
	XrayVersion   *string `json:"xray_version"`
	EngineBackend *string `json:"engine_backend"`
	AWGVersion    *string `json:"awg_version"`
}

func newNodeSystemView(i *nodes.HostInfo) *nodeSystemView {
	if i == nil {
		return nil
	}
	str := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	v := &nodeSystemView{OSName: str(i.OSName), KernelRelease: str(i.KernelRelease), Architecture: str(i.Architecture),
		CPUModel: str(i.CPUModel), PanelVersion: str(i.PanelVersion), XrayVersion: str(i.XrayVersion),
		EngineBackend: str(i.EngineBackend), AWGVersion: str(i.AWGVersion)}
	if i.CPUCores > 0 {
		c := i.CPUCores
		v.CPUCores = &c
	}
	return v
}

// nodeSyncView is a sync node's revision state (NodeSync).
type nodeSyncView struct {
	State                 nodes.SyncState `json:"state"`
	DesiredRevision       int64           `json:"desired_revision"`
	DurableRevision       int64           `json:"durable_revision"`
	Behind                int64           `json:"behind"`
	LastAckAt             *time.Time      `json:"last_ack_at"`
	LastFullAt            *time.Time      `json:"last_full_at"`
	LastFullReason        *string         `json:"last_full_reason"`
	OldestUnstoredSeconds *float64        `json:"oldest_unstored_seconds"`
	FailedPeers           int             `json:"failed_peers"`
}

func newNodeSyncView(s *nodes.Sync) *nodeSyncView {
	if s == nil {
		return nil
	}
	v := &nodeSyncView{State: s.State, DesiredRevision: s.DesiredRevision, DurableRevision: s.DurableRevision,
		Behind: s.Behind(), LastAckAt: s.LastAckAt, LastFullAt: s.LastFullAt, LastFullReason: s.LastFullReason,
		FailedPeers: s.FailedPeers}
	if d := s.OldestUnstored; d != nil {
		sec := d.Seconds()
		v.OldestUnstoredSeconds = &sec
	}
	return v
}

// nodeMetricsView is a node's heartbeats averaged over time buckets.
type nodeMetricsView struct {
	Range       string                 `json:"range"`
	StepSeconds int                    `json:"step_seconds"`
	From        time.Time              `json:"from"`
	To          time.Time              `json:"to"`
	Points      []nodeMetricsPointView `json:"points"`
}

type nodeMetricsPointView struct {
	At               time.Time `json:"at"`
	Samples          int       `json:"samples"`
	CPUPercent       float64   `json:"cpu_percent"`
	MemoryUsedBytes  int64     `json:"memory_used_bytes"`
	MemoryTotalBytes int64     `json:"memory_total_bytes"`
	RxBytesPerSecond int64     `json:"rx_bytes_per_second"`
	TxBytesPerSecond int64     `json:"tx_bytes_per_second"`
	ActivePeers      float64   `json:"active_peers"`
	RoundTripMs      *float64  `json:"round_trip_ms"`
	Load1m           *float64  `json:"load_1m"`
	DiskUsedBytes    *int64    `json:"disk_used_bytes"`
	DiskTotalBytes   *int64    `json:"disk_total_bytes"`
}

type nodeView struct {
	ID                      uuid.UUID             `json:"id"`
	Name                    string                `json:"name"`
	CountryCode             string                `json:"country_code"`
	City                    string                `json:"city"`
	RegionCode              string                `json:"region_code"`
	PublicHost              string                `json:"public_host"`
	VPNPort                 int                   `json:"vpn_port"`
	MaxPeers                int                   `json:"max_peers"`
	BandwidthMbps           int                   `json:"bandwidth_mbps"`
	EnrolmentStatus         nodes.EnrolmentStatus `json:"enrolment_status"`
	EnrolledAt              *time.Time            `json:"enrolled_at"`
	AdminState              nodes.AdminState      `json:"admin_state"`
	AdminStateReason        *string               `json:"admin_state_reason"`
	AdminStateChangedAt     time.Time             `json:"admin_state_changed_at"`
	Health                  nodes.Health          `json:"health"`
	HealthReason            *string               `json:"health_reason"`
	HealthChangedAt         time.Time             `json:"health_changed_at"`
	ConsecutiveOKHeartbeats int                   `json:"consecutive_ok_heartbeats"`
	LastHeartbeatAt         *time.Time            `json:"last_heartbeat_at"`
	AgentVersion            *string               `json:"agent_version"`
	Capabilities            []string              `json:"capabilities"`
	LatestHeartbeat         *heartbeatView        `json:"latest_heartbeat"`
	// System describes the node's host (Agent 0.1.3 and later); null when
	// its latest heartbeat reported nothing.
	System *nodeSystemView `json:"system"`
	// Sync is the node's revision sync (ADR-0048); null for a node on the
	// mailbox path.
	Sync  *nodeSyncView `json:"sync"`
	Tiers []string      `json:"tiers"`
	// Latitude and Longitude are the node's position (ADR-0040), both
	// null when not set.
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	// Engine is the "default" engine (kept for clients of a single engine);
	// Engines lists every engine, withdrawn ones included.
	Engine  *engineView  `json:"engine"`
	Engines []engineView `json:"engines"`
	// AutoEnable: the worker enables the node after a successful
	// connection probe (ADR-0030).
	AutoEnable bool          `json:"auto_enable"`
	Probe      nodeProbeView `json:"probe"`
	// FleetEnabled: an operator opted the node into the fleet (ADR-0048,
	// PUT /admin/nodes/{nodeID}/fleet); in every node answer.
	FleetEnabled bool `json:"fleet_enabled"`
	// SetupKind is how the one-command setup installs the node's server
	// (standard or fleet); null for a node created without it.
	SetupKind *nodes.SetupKind `json:"setup_kind"`
	// DecommissionedAt is set once the node was retired for good, with the
	// administrator and the reason.
	DecommissionedAt   *time.Time `json:"decommissioned_at"`
	DecommissionedBy   *uuid.UUID `json:"decommissioned_by"`
	DecommissionReason *string    `json:"decommission_reason"`
	CreatedBy          *uuid.UUID `json:"created_by"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	// Fleet is the node's fleet state (ADR-0048 Phase 3), in the GET
	// answers while the fleet mode is on or the node still holds live
	// fleet installations; absent otherwise.
	Fleet *nodeFleetView `json:"fleet,omitempty"`
}

// nodeFleetView is a node's fleet state.
type nodeFleetView struct {
	Eligible      bool    `json:"eligible"`
	Reason        *string `json:"reason"`
	Installations int64   `json:"installations"`
	Provisioning  int64   `json:"provisioning"`
	Revoking      int64   `json:"revoking"`
	Failed        int64   `json:"failed"`
}

// withFleet adds the nodes' fleet state to their views (nodes:read).
func (h *handlers) withFleet(r *http.Request, p *authctx.Principal, views []nodeView) error {
	ids := make([]uuid.UUID, len(views))
	for i, v := range views {
		ids[i] = v.ID
	}
	states, err := h.VPN.AdminNodeFleet(r.Context(), p, ids)
	if err != nil {
		return err
	}
	for i := range views {
		st, ok := states[views[i].ID]
		if !ok {
			continue
		}
		fv := &nodeFleetView{Eligible: st.Eligible, Installations: st.Active, Provisioning: st.Provisioning, Revoking: st.Revoking,
			Failed: st.Failed}
		if st.Reason != "" {
			reason := st.Reason
			fv.Reason = &reason
		}
		views[i].Fleet = fv
	}
	return nil
}

// nodeProbeView is the state of the node's connection probe.
type nodeProbeView struct {
	RequestedAt *time.Time           `json:"requested_at"`
	NextAt      *time.Time           `json:"next_at"`
	Failures    int                  `json:"consecutive_failures"`
	Last        *nodeProbeResultView `json:"last"`
	Failing     bool                 `json:"failing"`
	// PeerInstalled: the node holds the probe's permanent peer (ADR-0039).
	PeerInstalled bool `json:"peer_installed"`
}

type nodeProbeResultView struct {
	At         time.Time `json:"at"`
	OK         bool      `json:"ok"`
	Stage      string    `json:"stage"`
	Error      *string   `json:"error"`
	DurationMS int64     `json:"duration_ms"`
}

func newNodeProbeView(n *nodes.Node) nodeProbeView {
	p := n.Status.Probe
	v := nodeProbeView{RequestedAt: p.RequestedAt, NextAt: p.NextAt, Failures: p.Failures, Failing: n.TunnelFailing(),
		PeerInstalled: p.PeerInstalled}
	if l := p.Last; l != nil {
		v.Last = &nodeProbeResultView{At: l.At, OK: l.OK, Stage: l.Stage, Error: l.Error, DurationMS: l.Duration.Milliseconds()}
	}
	return v
}

func newNodeView(n *nodes.Node) nodeView {
	v := nodeView{ID: n.ID, Name: n.Name, CountryCode: n.CountryCode, City: n.City, RegionCode: n.RegionCode,
		PublicHost: n.PublicHost, VPNPort: n.VPNPort, MaxPeers: n.MaxPeers, BandwidthMbps: n.BandwidthMbps,
		EnrolmentStatus: n.EnrolmentStatus, EnrolledAt: n.EnrolledAt, AdminState: n.AdminState,
		AdminStateReason: n.AdminStateReason, AdminStateChangedAt: n.AdminStateChangedAt,
		Health: n.Status.Health, HealthReason: n.Status.HealthReason, HealthChangedAt: n.Status.HealthChangedAt,
		ConsecutiveOKHeartbeats: n.Status.ConsecutiveOK, LastHeartbeatAt: n.Status.LastHeartbeatAt,
		AgentVersion: n.Status.AgentVersion, Capabilities: regions(n.Status.Capabilities),
		Latitude: n.Latitude, Longitude: n.Longitude,
		AutoEnable: n.AutoEnable, FleetEnabled: n.FleetEnabled, SetupKind: n.SetupKind, Probe: newNodeProbeView(n), System: newNodeSystemView(n.Status.System), Sync: newNodeSyncView(n.Sync),
		DecommissionedAt: n.DecommissionedAt, DecommissionedBy: n.DecommissionedBy, DecommissionReason: n.DecommissionReason,
		CreatedBy: n.CreatedBy, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt}
	if n.Latest != nil {
		hv := newHeartbeatView(*n.Latest)
		v.LatestHeartbeat = &hv
	}
	v.Tiers = n.Tiers
	if v.Tiers == nil {
		v.Tiers = []string{}
	}
	if e := n.Engine; e != nil {
		ev := newEngineView(e)
		v.Engine = &ev
	}
	v.Engines = make([]engineView, 0, len(n.Engines))
	for _, e := range n.Engines {
		v.Engines = append(v.Engines, newEngineView(e))
	}
	return v
}

func newEngineView(e *nodes.Engine) engineView {
	ev := engineView{EngineID: e.ID, Kind: e.Kind, ServerPublicKey: base64.StdEncoding.EncodeToString(e.ServerPublicKey),
		ListenPort: e.ListenPort, IPv4Subnet: e.IPv4Subnet.String(), Params: []engineParamView{}, ReportedAt: e.ReportedAt,
		WithdrawnAt: e.WithdrawnAt}
	if e.HasIPv6() {
		s := e.IPv6Subnet.String()
		ev.IPv6Subnet = &s
	}
	for _, p := range e.Params {
		ev.Params = append(ev.Params, engineParamView{p.Key, p.Value})
	}
	return ev
}

type engineParamView struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// engineView is a VPN engine a node's Agent reported.
type engineView struct {
	EngineID        string            `json:"engine_id"`
	Kind            string            `json:"kind"`
	ServerPublicKey string            `json:"server_public_key"`
	ListenPort      int               `json:"listen_port"`
	IPv4Subnet      string            `json:"ipv4_subnet"`
	IPv6Subnet      *string           `json:"ipv6_subnet"`
	Params          []engineParamView `json:"params"`
	ReportedAt      time.Time         `json:"reported_at"`
	WithdrawnAt     *time.Time        `json:"withdrawn_at"`
}

type nodeCertificateView struct {
	ID                uuid.UUID  `json:"id"`
	Serial            string     `json:"serial"`
	FingerprintSHA256 string     `json:"fingerprint_sha256"`
	Issuer            string     `json:"issuer"`
	NotBefore         time.Time  `json:"not_before"`
	NotAfter          time.Time  `json:"not_after"`
	IssuedVia         string     `json:"issued_via"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	RevokedAt         *time.Time `json:"revoked_at"`
	RevokedReason     *string    `json:"revoked_reason"`
	RevokedBy         *uuid.UUID `json:"revoked_by"`
}

func newNodeCertificateView(c *nodes.Certificate, now time.Time) nodeCertificateView {
	st := "active"
	switch {
	case c.RevokedAt != nil:
		st = "revoked"
	case !now.Before(c.NotAfter):
		st = "expired"
	}
	return nodeCertificateView{ID: c.ID, Serial: c.Serial, FingerprintSHA256: hex.EncodeToString(c.Fingerprint),
		Issuer: c.Issuer, NotBefore: c.NotBefore, NotAfter: c.NotAfter, IssuedVia: c.IssuedVia, Status: st,
		CreatedAt: c.CreatedAt, RevokedAt: c.RevokedAt, RevokedReason: c.RevokedReason, RevokedBy: c.RevokedBy}
}

// --- handlers -------------------------------------------------------------------

type nodeRequest struct {
	Name          *string   `json:"name"`
	CountryCode   *string   `json:"country_code"`
	City          *string   `json:"city"`
	RegionCode    *string   `json:"region_code"`
	PublicHost    *string   `json:"public_host"`
	VPNPort       *int      `json:"vpn_port"`
	MaxPeers      *int      `json:"max_peers"`
	BandwidthMbps *int      `json:"bandwidth_mbps"`
	Tiers         *[]string `json:"tiers"`
	// Latitude and Longitude are the node's position (ADR-0040): both
	// numbers, or both null to remove it. json.RawMessage tells a missing
	// member (nil) from null.
	Latitude  json.RawMessage `json:"latitude"`
	Longitude json.RawMessage `json:"longitude"`
}

// empty reports whether the body names no attribute.
func (q nodeRequest) empty() bool {
	return q.Name == nil && q.CountryCode == nil && q.City == nil && q.RegionCode == nil && q.PublicHost == nil &&
		q.VPNPort == nil && q.MaxPeers == nil && q.BandwidthMbps == nil && q.Tiers == nil &&
		q.Latitude == nil && q.Longitude == nil
}

// fields maps a checked request (check returned nil) to the service's
// fields. Both coordinates null removes the position on update and means
// no position on create.
func (q nodeRequest) fields() nodes.Fields {
	f := nodes.Fields{Name: q.Name, CountryCode: q.CountryCode, City: q.City, RegionCode: q.RegionCode,
		PublicHost: q.PublicHost, VPNPort: q.VPNPort, MaxPeers: q.MaxPeers, BandwidthMbps: q.BandwidthMbps, Tiers: q.Tiers}
	lat, latNull, _ := coordinate(q.Latitude)
	lon, lonNull, _ := coordinate(q.Longitude)
	f.Latitude, f.Longitude = lat, lon
	f.ClearPosition = latNull && lonNull
	return f
}

// coordinate decodes a latitude or longitude member: (nil, false) when
// missing, (nil, true) when null, the number otherwise; ok is false for any
// other JSON value.
func coordinate(raw json.RawMessage) (v *float64, null, ok bool) {
	switch {
	case raw == nil:
		return nil, false, true
	case string(raw) == "null":
		return nil, true, true
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, false, false
	}
	return &f, false, true
}

// checkPosition: each coordinate is a number or null, and both are given
// together (both numbers, or both null). The error names the coordinate
// that is missing, or the null one next to a number.
func (q nodeRequest) checkPosition(fc *fieldCheck) {
	lat, latNull, latOK := coordinate(q.Latitude)
	lon, lonNull, lonOK := coordinate(q.Longitude)
	if !latOK {
		*fc = append(*fc, httpx.FieldError{Field: "latitude", Reason: "must be a number or null"})
	}
	if !lonOK {
		*fc = append(*fc, httpx.FieldError{Field: "longitude", Reason: "must be a number or null"})
	}
	if !latOK || !lonOK || (lat != nil) == (lon != nil) && latNull == lonNull {
		return
	}
	field := "longitude"
	if q.Latitude == nil || latNull && q.Longitude != nil {
		field = "latitude"
	}
	*fc = append(*fc, httpx.FieldError{Field: field,
		Reason: "latitude and longitude are set together: both numbers, or both null to remove the position"})
}

func (q nodeRequest) check() error {
	var fc fieldCheck
	q.checkPosition(&fc)
	for _, f := range []struct {
		name string
		v    *string
	}{{"name", q.Name}, {"country_code", q.CountryCode}, {"city", q.City}, {"region_code", q.RegionCode}, {"public_host", q.PublicHost}} {
		if f.v != nil {
			fc.optional(f.name, *f.v, 1024)
		}
	}
	if q.Tiers != nil {
		for _, t := range *q.Tiers {
			fc.optional("tiers", t, 64)
		}
	}
	return fc.err()
}

func (h *handlers) adminListNodes(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := nodes.Filter{
		AdminState: nodes.AdminState(q.Get("admin_state")), Health: nodes.Health(q.Get("health")), RegionCode: q.Get("region_code"),
	}
	switch q.Get("include_decommissioned") {
	case "", "false":
	case "true":
		f.IncludeDecommissioned = true
	default:
		return httpx.ErrValidation(httpx.FieldError{Field: "include_decommissioned", Reason: "must be true or false"})
	}
	list, err := h.Nodes.AdminList(r.Context(), p, f)
	if err != nil {
		return err
	}
	out := make([]nodeView, len(list))
	for i, n := range list {
		out[i] = newNodeView(n)
	}
	if err := h.withFleet(r, p, out); err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminCreateNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var req nodeRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if err := req.check(); err != nil {
		return err
	}
	n, err := h.Nodes.Create(r.Context(), p, req.fields())
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/admin/nodes/"+n.ID.String())
	return writeData(w, r, http.StatusCreated, newNodeView(n))
}

func (h *handlers) adminGetNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	n, err := h.Nodes.AdminGet(r.Context(), p, id)
	if err != nil {
		return err
	}
	out := []nodeView{newNodeView(n)}
	if err := h.withFleet(r, p, out); err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, out[0])
}

func (h *handlers) adminUpdateNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	var req nodeRequest
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.empty() {
		return httpx.ErrInvalidRequest("nothing to update")
	}
	if err := req.check(); err != nil {
		return err
	}
	n, err := h.Nodes.Update(r.Context(), p, id, req.fields())
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newNodeView(n))
}

// decodeOptional decodes a JSON body if the request has one (an empty body
// leaves dst unchanged).
func decodeOptional(r *http.Request, dst any) error {
	if r.ContentLength == 0 {
		return nil
	}
	return decode(r, dst)
}

// adminNodeState returns the handler for one administrative state action.
func (h *handlers) adminNodeState(state nodes.AdminState) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := principal(r)
		if err != nil {
			return err
		}
		id, err := uuidParam(r, "nodeID", "node ID")
		if err != nil {
			return err
		}
		var req struct {
			Reason *string `json:"reason"`
		}
		if err := decodeOptional(r, &req); err != nil {
			return err
		}
		if req.Reason != nil {
			var fc fieldCheck
			fc.optional("reason", *req.Reason, maxReasonLength*4)
			if err := fc.err(); err != nil {
				return err
			}
		}
		n, err := h.Nodes.SetAdminState(r.Context(), p, id, state, req.Reason)
		if err != nil {
			return err
		}
		return writeData(w, r, http.StatusOK, newNodeView(n))
	}
}

// adminSetNodeFleet opts a node into the fleet or out of it
// (nodes.Service.SetFleetEnabled; ADR-0048, security review S1).
func (h *handlers) adminSetNodeFleet(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	if req.Enabled == nil {
		return httpx.ErrValidation(httpx.FieldError{Field: "enabled", Reason: "is required"})
	}
	n, err := h.Nodes.SetFleetEnabled(r.Context(), p, id, *req.Enabled)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newNodeView(n))
}

// adminDeleteNode removes a node no customer ever used (nodes.Service.Delete).
func (h *handlers) adminDeleteNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	if err := h.Nodes.Delete(r.Context(), p, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// adminDecommissionNode retires a node for good (nodes.Service.Decommission).
func (h *handlers) adminDecommissionNode(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &req); err != nil {
		return err
	}
	var fc fieldCheck
	fc.required("reason", req.Reason, maxReasonLength*4)
	if err := fc.err(); err != nil {
		return err
	}
	n, err := h.Nodes.Decommission(r.Context(), p, id, req.Reason)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newNodeView(n))
}

func (h *handlers) adminIssueEnrolmentToken(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	tok, err := h.Nodes.IssueEnrolmentToken(r.Context(), p, id)
	if err != nil {
		return err
	}
	// The plaintext token appears only in this response (Cache-Control:
	// no-store is set for every API response). The endpoint is deliberately
	// not idempotent: storing the response would store the token.
	return writeData(w, r, http.StatusCreated, struct {
		NodeID    uuid.UUID `json:"node_id"`
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}{tok.NodeID, tok.Token, tok.ExpiresAt})
}

func (h *handlers) adminListNodeCertificates(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	list, err := h.Nodes.AdminCertificates(r.Context(), p, id)
	if err != nil {
		return err
	}
	now := h.Now()
	out := make([]nodeCertificateView, len(list))
	for i, c := range list {
		out[i] = newNodeCertificateView(c, now)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminRevokeNodeCertificate(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	certID, err := uuidParam(r, "certificateID", "certificate ID")
	if err != nil {
		return err
	}
	c, err := h.Nodes.RevokeCertificate(r.Context(), p, id, certID)
	if err != nil {
		return err
	}
	return writeData(w, r, http.StatusOK, newNodeCertificateView(c, h.Now()))
}

func (h *handlers) adminListNodeHeartbeats(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return httpx.ErrValidation(httpx.FieldError{Field: "limit", Reason: "must be an integer"})
		}
		limit = n
	}
	list, err := h.Nodes.AdminHeartbeats(r.Context(), p, id, limit)
	if err != nil {
		return err
	}
	out := make([]heartbeatView, len(list))
	for i, hb := range list {
		out[i] = newHeartbeatView(hb)
	}
	return writeData(w, r, http.StatusOK, out)
}

func (h *handlers) adminNodeMetrics(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "nodeID", "node ID")
	if err != nil {
		return err
	}
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = "24h"
	}
	m, err := h.Nodes.AdminMetrics(r.Context(), p, id, rng)
	if err != nil {
		return err
	}
	out := nodeMetricsView{Range: m.Range.Name, StepSeconds: int(m.Range.Step.Seconds()), From: m.From, To: m.To,
		Points: make([]nodeMetricsPointView, len(m.Points))}
	for i, pt := range m.Points {
		out.Points[i] = nodeMetricsPointView{At: pt.At, Samples: pt.Samples, CPUPercent: pt.CPUPercent,
			MemoryUsedBytes: pt.MemoryUsedBytes, MemoryTotalBytes: pt.MemoryTotalBytes, RxBytesPerSecond: pt.RxBytesPerSec,
			TxBytesPerSecond: pt.TxBytesPerSec, ActivePeers: pt.ActivePeers, RoundTripMs: pt.RoundTripMs, Load1m: pt.Load1,
			DiskUsedBytes: pt.DiskUsedBytes, DiskTotalBytes: pt.DiskTotalBytes}
	}
	return writeData(w, r, http.StatusOK, out)
}
