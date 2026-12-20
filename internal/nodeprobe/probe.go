// Package nodeprobe checks a node the way a customer uses it: it makes sure
// the node holds the probe's own peer (through its Agent), opens a real
// AmneziaWG tunnel to the node's public endpoint from this process
// (userspace AmneziaWG on a gVisor network stack, no privileges needed) and
// sends an HTTP request through the tunnel (ADR-0030).
//
// A heartbeat only says the Agent and 3x-ui are up. The probe also proves
// that the UDP port is reachable through every firewall on the way, that
// the inbound listens and accepts the obfuscation parameters the Core
// hands to clients, and that traffic leaves the node.
//
// Every change of an inbound's clients resets the sessions of all clients
// on it for about 15 s (ADR-0028). The probe's peer therefore stays on the
// node (ADR-0039): the first probe of a node adds it (one reset, before the
// node has customers when it is set up), and every later probe finds it
// there and changes nothing, so enabled nodes can be probed routinely.
package nodeprobe

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	"github.com/google/uuid"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// Stages, in order. A failed probe reports the stage it failed in.
const (
	StagePrepare   = "prepare"
	StageAddPeer   = "add_peer"
	StageHandshake = "handshake"
	StageTraffic   = "traffic"
	StageDone      = "done"
)

// Defaults.
const (
	DefaultHandshakeTimeout = 30 * time.Second
	// DefaultTrafficTimeout covers 3x-ui's way of starting the data path:
	// after the first client of an AmneziaWG inbound is added, the tunnel
	// answers at once but its traffic reaches Xray only once 3x-ui has
	// restarted Xray, which its 30-second check does. Until then each
	// connection through the tunnel is refused.
	DefaultTrafficTimeout = 45 * time.Second
	// trafficRetry is the pause between attempts of the traffic stage.
	trafficRetry = time.Second
	// mtu matches the client configuration's default (VPN_CLIENT_MTU).
	mtu = 1280
	// keepalive keeps NAT state open while the probe runs.
	keepalive = 5
	// maxErrorLength mirrors the vpn_node_status CHECK.
	maxErrorLength = 500
)

// Commander sends one command to a node's Agent and waits for its result
// (provisioning.Mailbox).
type Commander interface {
	Execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error)
}

// Peer is the probe's peer on the node: its ID and private key.
type Peer struct {
	ID  uuid.UUID
	Key *ecdh.PrivateKey
}

// Target is the node and engine to probe.
type Target struct {
	NodeID uuid.UUID
	// Host and Port are the endpoint clients dial (vpn_nodes.public_host
	// and vpn_port).
	Host string
	Port int
	// Engine is the engine as the Agent reported it.
	Engine *nodes.Engine
	// Address is the probe peer's IPv4 tunnel address (ipam.ProbeAddress);
	// AddressV6 its IPv6 address when the engine is dual stack.
	Address   netip.Addr
	AddressV6 netip.Addr
	// Peer is the probe's permanent peer (ADR-0039).
	Peer Peer
}

// Result is the outcome of one probe.
type Result struct {
	OK       bool
	Stage    string
	Error    string
	Duration time.Duration
	// HTTPStatus is the status of the request through the tunnel.
	HTTPStatus int
	// PeerApplied: the Agent confirmed the probe's peer.
	PeerApplied bool
}

// Prober runs probes. The zero timeouts mean the defaults.
type Prober struct {
	Commands Commander
	// URL is fetched through the tunnel. Any HTTP response proves that
	// traffic went through the node and back.
	URL              string
	HandshakeTimeout time.Duration
	TrafficTimeout   time.Duration
	// Resolve looks up host names outside the tunnel (net.DefaultResolver
	// when nil): the node's endpoint, and the URL's host.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Peers keeps the probe's permanent peers; Keys seals their private
	// keys (SealerFor).
	Peers PeerStore
	Keys  *devices.KeySealer
	Log   *slog.Logger
}

// ValidateURL checks a probe URL: absolute http or https, with a host.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return errors.New("must be an absolute http or https URL without credentials")
	}
	return nil
}

func (p *Prober) resolve(ctx context.Context, host string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap(), nil
	}
	lookup := p.Resolve
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	addrs, err := lookup(ctx, host)
	if err != nil {
		return netip.Addr{}, err
	}
	// IPv4 first: the tunnel's egress is IPv4 unless the engine is dual
	// stack, and most endpoints are IPv4.
	for _, a := range addrs {
		if a.Unmap().Is4() {
			return a.Unmap(), nil
		}
	}
	if len(addrs) > 0 {
		return addrs[0], nil
	}
	return netip.Addr{}, fmt.Errorf("%s has no address", host)
}

// Run probes the target. It asks the Agent to ensure the probe's peer,
// which changes nothing on the node when the peer is there already, and
// leaves the peer on the node.
func (p *Prober) Run(ctx context.Context, t Target) (res Result) {
	start := time.Now()
	res.Stage = StagePrepare
	defer func() {
		res.Duration = time.Since(start)
		if len(res.Error) > maxErrorLength {
			res.Error = res.Error[:maxErrorLength-3] + "..."
		}
	}()
	fail := func(err error) Result {
		res.OK, res.Error = false, oneLine(err.Error())
		return res
	}

	if t.Peer.Key == nil || t.Peer.ID == uuid.Nil {
		return fail(errors.New("no probe peer"))
	}
	if t.Engine == nil || len(t.Engine.ServerPublicKey) != 32 {
		return fail(errors.New("the node has not reported its engine"))
	}
	if !t.Address.Is4() || !t.Engine.IPv4Subnet.Contains(t.Address) {
		return fail(fmt.Errorf("the probe address %s is not in the engine's subnet %s", t.Address, t.Engine.IPv4Subnet))
	}
	if t.Engine.HasIPv6() && (!t.AddressV6.Is6() || !t.Engine.IPv6Subnet.Contains(t.AddressV6)) {
		return fail(fmt.Errorf("the IPv6 probe address %s is not in the engine's subnet %s", t.AddressV6, t.Engine.IPv6Subnet))
	}
	if err := ValidateURL(p.URL); err != nil {
		return fail(fmt.Errorf("probe URL: %w", err))
	}
	endpointIP, err := p.resolve(ctx, t.Host)
	if err != nil {
		return fail(fmt.Errorf("resolve the node's host %s: %w", t.Host, err))
	}
	key := t.Peer.Key
	allowed := []string{netip.PrefixFrom(t.Address, 32).String()}
	if t.Engine.HasIPv6() {
		allowed = append(allowed, netip.PrefixFrom(t.AddressV6, 128).String())
	}

	// add_peer: the Agent adds the probe's client to the inbound, or finds
	// it there unchanged (no change to the inbound, no session reset). A
	// node that syncs by revision gets the peer from the change log; the
	// probe waits for the engine's result instead of sending a command.
	res.Stage = StageAddPeer
	synced, err := p.nodeSyncs(ctx, t.NodeID)
	if err != nil {
		return fail(err)
	}
	if synced {
		if err := p.waitInstalled(ctx, t.Peer.ID); err != nil {
			return fail(err)
		}
	} else if err := p.ensurePeer(ctx, t, key.PublicKey().Bytes(), allowed); err != nil {
		return fail(err)
	}
	res.PeerApplied = true

	// handshake: a real AmneziaWG session with the node's public endpoint.
	res.Stage = StageHandshake
	tunDev, tnet, err := netstack.CreateNetTUN([]netip.Addr{t.Address}, nil, mtu)
	if err != nil {
		return fail(fmt.Errorf("create the tunnel: %w", err))
	}
	dev := device.NewDevice(tunDev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer dev.Close()
	if err := dev.IpcSet(uapiConfig(key, t.Engine, netip.AddrPortFrom(endpointIP, uint16(t.Port)))); err != nil { //nolint:gosec // vpn_port is 1..65535 (CHECK)
		return fail(fmt.Errorf("configure the tunnel: %w", err))
	}
	if err := dev.Up(); err != nil {
		return fail(fmt.Errorf("start the tunnel: %w", err))
	}
	if err := waitHandshake(ctx, dev, durationOr(p.HandshakeTimeout, DefaultHandshakeTimeout)); err != nil {
		return fail(err)
	}

	// traffic: an HTTP request through the tunnel, out of the node.
	res.Stage = StageTraffic
	status, err := p.fetch(ctx, tnet)
	if err != nil {
		return fail(fmt.Errorf("request through the tunnel: %w", err))
	}
	res.HTTPStatus = status
	res.Stage, res.OK = StageDone, true
	return res
}

// ensurePeer asks the Agent to add the probe peer (EnsurePeer by the
// mailbox).
func (p *Prober) ensurePeer(ctx context.Context, t Target, publicKey []byte, allowed []string) error {
	engine := ""
	if t.Engine.ID != nodes.DefaultEngineID {
		engine = t.Engine.ID
	}
	r, err := p.Commands.Execute(ctx, t.NodeID, provisioning.CommandEnsurePeer, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_EnsurePeer{EnsurePeer: &agentv1.EnsurePeer{Peer: &agentv1.Peer{
			PeerId: t.Peer.ID.String(), PublicKey: publicKey, AllowedIps: allowed,
			Generation: provisioning.ProbePeerGeneration, EngineId: engine,
		}}},
	})
	if err != nil {
		return fmt.Errorf("the Agent did not add the probe peer: %w", err)
	}
	if r.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK {
		return fmt.Errorf("the Agent refused the probe peer (%s): %s", strings.ToLower(strings.TrimPrefix(r.GetStatus().String(), "COMMAND_STATUS_")), r.GetMessage())
	}
	return nil
}

// uapiConfig renders the client's device configuration (the UAPI form of
// the client configuration the Core hands out, internal/vpn).
func uapiConfig(key *ecdh.PrivateKey, e *nodes.Engine, endpoint netip.AddrPort) string {
	var b strings.Builder
	fmt.Fprintf(&b, "private_key=%s\n", hex.EncodeToString(key.Bytes()))
	for _, prm := range e.Params {
		k, v := uapiParam(prm)
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	fmt.Fprintf(&b, "public_key=%s\n", hex.EncodeToString(e.ServerPublicKey))
	fmt.Fprintf(&b, "endpoint=%s\n", endpoint)
	fmt.Fprintf(&b, "persistent_keepalive_interval=%d\n", keepalive)
	b.WriteString("allowed_ip=0.0.0.0/0\n")
	return b.String()
}

// uapiParams are the device keys of the AmneziaWG 3.1 parameters; Jc,
// Jmin, ..., I5 are their configuration keys in lower case.
var uapiParams = map[string]string{
	"HeaderProtectionKey":    "header_protection_key",
	"ContentPaddingAddition": "content_padding_addition",
	"RekeyAfterTime":         "rekey_after_time",
	"RekeyTimeout":           "rekey_timeout",
	"RejectAfterTime":        "reject_after_time",
	"KeepaliveTimeout":       "keepalive_timeout",
	"MaxHandshakeAttempts":   "max_handshake_attempts",
	"RandomTrailers":         "random_trailers",
	"DisableCookies":         "disable_cookies",
}

// uapiParam translates a configuration parameter into its device form. The
// device takes the header protection key in hex and the switches as
// booleans. Values are the Core's validated canonical ones (nodes).
func uapiParam(p nodes.EngineParam) (key, value string) {
	key, ok := uapiParams[p.Key]
	if !ok {
		return strings.ToLower(p.Key), p.Value
	}
	switch p.Key {
	case "HeaderProtectionKey":
		raw, err := base64.StdEncoding.DecodeString(p.Value)
		if err != nil {
			// Unreachable for a validated engine; the device refuses it.
			return key, p.Value
		}
		return key, hex.EncodeToString(raw)
	case "RandomTrailers", "DisableCookies":
		return key, strconv.FormatBool(p.Value == "on")
	}
	return key, p.Value
}

// waitHandshake waits until the device has completed a handshake.
func waitHandshake(ctx context.Context, dev *device.Device, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err := dev.IpcGet()
		if err == nil && handshakeDone(st) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("no handshake with the node within %s: check that UDP port is open to the internet and the inbound is running", timeout)
		case <-tick.C:
		}
	}
}

func handshakeDone(uapi string) bool {
	for _, line := range strings.Split(uapi, "\n") {
		if v, ok := strings.CutPrefix(line, "last_handshake_time_sec="); ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				return true
			}
		}
	}
	return false
}

// fetch requests p.URL through the tunnel until it is answered or the
// traffic timeout passes: a refused or failed attempt is repeated every
// trafficRetry, since a node's data path can start after its tunnel does
// (DefaultTrafficTimeout). Names are resolved outside the tunnel; the
// connection itself goes through it.
func (p *Prober) fetch(ctx context.Context, tnet *netstack.Net) (int, error) {
	timeout := durationOr(p.TrafficTimeout, DefaultTrafficTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ip, err := p.resolve(ctx, host)
			if err != nil {
				return nil, err
			}
			return tnet.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		},
		Proxy:                 nil,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var last error // the last failure that says more than the deadline
	for attempt := 1; ; attempt++ {
		status, err := p.get(ctx, client)
		if err == nil {
			return status, nil
		}
		if last == nil || ctx.Err() == nil {
			last = err
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("no answer within %s (%d attempts): %w", timeout, attempt, last)
		case <-time.After(trafficRetry):
		}
	}
}

// get makes one request for p.URL and returns its status.
func (p *Prober) get(ctx context.Context, client *http.Client) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.URL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "routevpn-node-probe")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, nil
}

// removePeer asks the Agent to remove a probe peer that another one
// replaced; failures are logged (the node's next reconciliation removes it,
// since the Core no longer sends it).
func (p *Prober) removePeer(ctx context.Context, nodeID, peerID uuid.UUID) {
	ctx, cancel := context.WithTimeout(ctx, provisioning.CommandTimeout+5*time.Second)
	defer cancel()
	r, err := p.Commands.Execute(ctx, nodeID, provisioning.CommandRevokePeer, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_RevokePeer{RevokePeer: &agentv1.RevokePeer{PeerId: peerID.String(), Generation: provisioning.ProbePeerGeneration + 1}},
	})
	if err == nil && r.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK {
		err = fmt.Errorf("status %s: %s", r.GetStatus(), r.GetMessage())
	}
	if err != nil && p.Log != nil {
		p.Log.WarnContext(ctx, "could not remove the replaced probe peer; the node's next reconciliation removes it",
			slog.String("node_id", nodeID.String()), slog.String("peer_id", peerID.String()), slog.String("error", err.Error()))
	}
}

func durationOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
