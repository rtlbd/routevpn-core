// Command harness prepares a RouteVPN stack for load testing and plays the
// VPN nodes' side during a test (docs/testing/load-testing.md).
//
//	harness prepare   create a plan, nodes with IP pools and enrolment tokens,
//	                  and verified customers with a subscription and a
//	                  device each, through the public and admin APIs; write
//	                  the state file used by the k6 scenarios
//	harness agents    enrol the nodes and act as their RouteVPN Agents:
//	                  heartbeats, the Connect stream (peer commands), and
//	                  periodic PeerUsage reports, until interrupted
//
// It talks to the API directly (not through Nginx) and gives every
// simulated client its own X-Forwarded-For address, which the API trusts
// from the compose networks, so per-IP limits apply per client as in
// production. It is test tooling: never point it at a production stack.
package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // TOTP (RFC 6238) uses HMAC-SHA1
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
)

// State is shared with the k6 scenarios (tests/load/scenarios.js).
type State struct {
	PlanID     string `json:"plan_id"`
	Region     string `json:"region"`
	Password   string `json:"password"`
	AdminTOTP  string `json:"admin_totp_secret"`
	AdminEmail string `json:"admin_email"`
	Users      []User `json:"users"`
	Nodes      []Node `json:"nodes"`
}

// User is one prepared customer.
type User struct {
	Email    string `json:"email"`
	IP       string `json:"ip"`
	DeviceID string `json:"device_id"`
}

// Node is one prepared VPN node.
type Node struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Subnet string `json:"subnet"`
	Token  string `json:"token"`
}

var client = &http.Client{Timeout: 30 * time.Second}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	if len(os.Args) < 2 {
		log.Fatal("usage: harness prepare|agents [flags]")
	}
	var err error
	switch os.Args[1] {
	case "prepare":
		err = prepare(os.Args[2:])
	case "agents":
		err = agents(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		log.Fatal(err)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// --- HTTP -------------------------------------------------------------------

type api struct{ base string }

type reply struct {
	status int
	body   map[string]any
}

func (r reply) data() map[string]any { d, _ := r.body["data"].(map[string]any); return d }

func (a api) call(method, path, token, ip string, body any) (reply, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, a.base+path, rd)
	if err != nil {
		return reply{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	resp, err := client.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	out := reply{status: resp.StatusCode}
	b, _ := io.ReadAll(resp.Body)
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out.body)
	}
	return out, nil
}

func (a api) must(want int, method, path, token, ip string, body any) (map[string]any, error) {
	r, err := a.call(method, path, token, ip, body)
	if err != nil {
		return nil, err
	}
	if r.status != want {
		return nil, fmt.Errorf("%s %s: status %d (want %d): %v", method, path, r.status, want, r.body)
	}
	return r.data(), nil
}

// totp computes an RFC 6238 code (30 s, 6 digits, SHA-1).
func totp(secret string, at time.Time) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return "", err
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30)) //nolint:gosec // positive time
	h := hmac.New(sha1.New, key)
	h.Write(msg[:])
	sum := h.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", code%1_000_000), nil
}

// adminLogin signs the superadmin in, enrolling 2FA on first use (the secret
// is kept in the state so later runs can sign in again).
func adminLogin(a api, st *State) (string, error) {
	email, password := os.Getenv("LOAD_ADMIN_EMAIL"), os.Getenv("LOAD_ADMIN_PASSWORD")
	if email == "" || password == "" {
		return "", errors.New("LOAD_ADMIN_EMAIL and LOAD_ADMIN_PASSWORD are required")
	}
	st.AdminEmail = email
	login, err := a.must(200, "POST", "/api/v1/auth/login", "", "10.254.0.1", map[string]string{"email": email, "password": password})
	if err != nil {
		return "", err
	}
	if login["mfa_required"] == true {
		if st.AdminTOTP == "" {
			return "", errors.New("the admin has 2FA but its secret is not in the state file")
		}
		var code string
		if code, err = totp(st.AdminTOTP, time.Now()); err != nil {
			return "", err
		}
		pair, err := a.must(200, "POST", "/api/v1/auth/mfa/verify", "", "10.254.0.1",
			map[string]string{"mfa_token": login["mfa"].(map[string]any)["token"].(string), "code": code})
		if err != nil {
			return "", err
		}
		return pair["access_token"].(string), nil
	}
	access := login["tokens"].(map[string]any)["access_token"].(string)
	setup, err := a.must(200, "POST", "/api/v1/profile/2fa/setup", access, "10.254.0.1", nil)
	if err != nil {
		return "", err
	}
	st.AdminTOTP = setup["secret"].(string)
	code, err := totp(st.AdminTOTP, time.Now())
	if err != nil {
		return "", err
	}
	if _, err := a.must(200, "POST", "/api/v1/profile/2fa/enable", access, "10.254.0.1", map[string]string{"password": password, "code": code}); err != nil {
		return "", err
	}
	return access, nil
}

var mailToken = regexp.MustCompile(`token=([A-Za-z0-9_-]{43})`)

func get(u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

// mailTokenFor polls Mailpit for the newest message to addr with subject.
func mailTokenFor(mailpit, addr, subject string) (string, error) {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := get(mailpit + "/api/v1/search?query=" + url.QueryEscape("to:"+addr))
		if err == nil {
			var list struct {
				Messages []struct{ ID, Subject string } `json:"messages"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&list)
			_ = resp.Body.Close()
			for _, m := range list.Messages {
				if !strings.Contains(m.Subject, subject) {
					continue
				}
				r, err := get(mailpit + "/api/v1/message/" + url.PathEscape(m.ID))
				if err != nil {
					return "", err
				}
				var msg struct{ Text string }
				_ = json.NewDecoder(r.Body).Decode(&msg)
				_ = r.Body.Close()
				if g := mailToken.FindStringSubmatch(msg.Text); g != nil {
					return g[1], nil
				}
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return "", fmt.Errorf("no %q e-mail to %s", subject, addr)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- prepare ----------------------------------------------------------------

func prepare(args []string) error {
	fs := flag.NewFlagSet("prepare", flag.ExitOnError)
	users := fs.Int("users", 200, "customers to create")
	nodesN := fs.Int("nodes", 4, "VPN nodes to create")
	parallel := fs.Int("parallel", 8, "concurrent customer registrations")
	statePath := fs.String("state", "state.json", "state file to write")
	_ = fs.Parse(args)
	// Test tooling only: it enables 2FA on the given superadmin, keeps its
	// secret in the state file, and creates a public plan, nodes and
	// customers. Refuse unless the operator says this is a test stack, and
	// check for the test mail catcher before changing anything.
	if os.Getenv("LOAD_TEST_NOT_PRODUCTION") != "yes" {
		return errors.New("refusing to run: set LOAD_TEST_NOT_PRODUCTION=yes to confirm the target is a disposable test stack")
	}
	a := api{base: env("LOAD_API_URL", "http://api:8080")}
	mailpit := env("LOAD_MAILPIT_URL", "http://mailpit:8025")
	resp, err := get(mailpit + "/api/v1/info")
	if err != nil {
		return fmt.Errorf("the Mailpit test mail catcher is not reachable at %s (a test stack has one): %w", mailpit, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the Mailpit test mail catcher at %s answered %d", mailpit, resp.StatusCode)
	}
	st := &State{Password: "load-test-" + randHex(8), Region: "ld-" + randHex(2)}
	if old, err := os.ReadFile(*statePath); err == nil {
		var prev State
		if json.Unmarshal(old, &prev) == nil {
			st.AdminTOTP = prev.AdminTOTP // keep the admin's 2FA secret across runs
		}
	}
	admin, err := adminLogin(a, st)
	if err != nil {
		return fmt.Errorf("admin: %w", err)
	}
	plan, err := a.must(201, "POST", "/api/v1/admin/plans", admin, "10.254.0.1", map[string]any{
		"code": "load-" + randHex(3), "name": "Load test", "duration_days": 30, "device_limit": 3,
		"prices": []map[string]any{{"currency": "BDT", "amount_minor": 30000}}})
	if err != nil {
		return err
	}
	st.PlanID = plan["id"].(string)
	for i := range *nodesN {
		name := fmt.Sprintf("load-%s-%d", st.Region, i)
		n, err := a.must(201, "POST", "/api/v1/admin/nodes", admin, "10.254.0.1", map[string]any{
			"name": name, "country_code": "SG", "city": "Singapore", "region_code": st.Region,
			"public_host": name + ".example.net", "vpn_port": 51820, "max_peers": 250, "bandwidth_mbps": 1000})
		if err != nil {
			return err
		}
		id := n["id"].(string)
		subnet := fmt.Sprintf("10.81.%d.0/24", i)
		if _, err := a.must(200, "PUT", "/api/v1/admin/nodes/"+id+"/ip-pool", admin, "10.254.0.1", map[string]string{"cidr": subnet}); err != nil {
			return err
		}
		tok, err := a.must(201, "POST", "/api/v1/admin/nodes/"+id+"/enrolment-token", admin, "10.254.0.1", nil)
		if err != nil {
			return err
		}
		st.Nodes = append(st.Nodes, Node{ID: id, Name: name, Subnet: subnet, Token: tok["token"].(string)})
	}
	log.Printf("created plan %s and %d nodes in region %s", st.PlanID, len(st.Nodes), st.Region)

	start := time.Now()
	st.Users = make([]User, *users)
	errs := make(chan error, *users)
	sem := make(chan struct{}, *parallel)
	var wg sync.WaitGroup
	var done atomic.Int64
	for i := range *users {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			u, err := prepareUser(a, mailpit, admin, st, i)
			if err != nil {
				errs <- fmt.Errorf("user %d: %w", i, err)
				return
			}
			st.Users[i] = u
			if n := done.Add(1); n%50 == 0 {
				log.Printf("%d/%d customers ready", n, *users)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		return err
	}
	log.Printf("%d customers ready in %s", *users, time.Since(start).Round(time.Second))
	b, _ := json.MarshalIndent(st, "", "  ") //nolint:gosec // the load customers' shared test password belongs in the state file (mode 0600)
	return os.WriteFile(*statePath, b, 0o600)
}

func prepareUser(a api, mailpit, admin string, st *State, i int) (User, error) {
	u := User{Email: fmt.Sprintf("load-%s-%04d@example.com", randHex(3), i), IP: fmt.Sprintf("10.200.%d.%d", i/250, i%250+1)}
	if _, err := a.must(202, "POST", "/api/v1/auth/register", "", u.IP, map[string]string{"email": u.Email, "password": st.Password}); err != nil {
		return u, err
	}
	tok, err := mailTokenFor(mailpit, u.Email, "Confirm")
	if err != nil {
		return u, err
	}
	if _, err := a.must(204, "POST", "/api/v1/auth/verify-email", "", u.IP, map[string]string{"token": tok}); err != nil {
		return u, err
	}
	login, err := a.must(200, "POST", "/api/v1/auth/login", "", u.IP, map[string]string{"email": u.Email, "password": st.Password})
	if err != nil {
		return u, err
	}
	access := login["tokens"].(map[string]any)["access_token"].(string)
	me, err := a.must(200, "GET", "/api/v1/profile", access, u.IP, nil)
	if err != nil {
		return u, err
	}
	if _, err := a.must(201, "POST", "/api/v1/admin/subscriptions", admin, "10.254.0.1",
		map[string]string{"user_id": me["id"].(string), "plan_id": st.PlanID}); err != nil {
		return u, err
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return u, err
	}
	dev, err := a.must(201, "POST", "/api/v1/devices", access, u.IP, map[string]string{"name": "Load", "platform": "android",
		"public_key": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())})
	if err != nil {
		return u, err
	}
	u.DeviceID = dev["id"].(string)
	return u, nil
}

// --- agents -----------------------------------------------------------------

type nodeAgent struct {
	node   Node
	client agentv1.AgentServiceClient
	key    []byte

	mu    sync.Mutex
	peers map[string]*peerCounters
	seq   uint64

	// smu guards stream: gRPC allows one sender at a time, and the stream is
	// replaced when it is opened again after a gateway went away.
	smu    sync.Mutex
	stream grpc.BidiStreamingClient[agentv1.ConnectRequest, agentv1.ConnectResponse]

	commands   atomic.Int64
	reconnects atomic.Int64
}

// send writes one message on the current Connect stream.
func (na *nodeAgent) send(m *agentv1.ConnectRequest) error {
	na.smu.Lock()
	defer na.smu.Unlock()
	return na.stream.Send(m)
}

// keepConnected serves the Connect stream and, like a real Agent, opens a
// new one (through the balancer, possibly to another gateway replica)
// whenever it ends, until ctx is done.
func (na *nodeAgent) keepConnected(ctx context.Context, stream grpc.BidiStreamingClient[agentv1.ConnectRequest, agentv1.ConnectResponse]) {
	for {
		na.serve(stream)
		if ctx.Err() != nil {
			return
		}
		backoff := 500 * time.Millisecond
		for {
			s, err := na.client.Connect(ctx)
			if err == nil {
				stream = s
				break
			}
			if ctx.Err() != nil {
				return
			}
			log.Printf("connect %s: %v (retrying in %s)", na.node.Name, err, backoff)
			time.Sleep(backoff)
			backoff = min(2*backoff, 10*time.Second)
		}
		na.smu.Lock()
		na.stream = stream
		na.smu.Unlock()
		na.reconnects.Add(1)
		log.Printf("node %s: Connect stream opened again", na.node.Name)
	}
}

type peerCounters struct{ rx, tx uint64 }

var engineParams = map[string]string{
	"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35",
	"H1": "1015214312", "H2": "1350826210", "H3": "1797442106", "H4": "2045112961",
}

func agents(args []string) error {
	fs := flag.NewFlagSet("agents", flag.ExitOnError)
	statePath := fs.String("state", "state.json", "state file written by prepare")
	usageEvery := fs.Duration("usage-interval", 10*time.Second, "how often each node reports PeerUsage")
	_ = fs.Parse(args)
	b, err := os.ReadFile(*statePath)
	if err != nil {
		return err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pemData, err := os.ReadFile(env("LOAD_NODE_CA_FILE", "/ca.crt"))
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemData) {
		return errors.New("no CA certificate")
	}
	addr := env("LOAD_NODEGW_ADDR", "nodegw:9443")
	dial := func(cert *tls.Certificate) (agentv1.AgentServiceClient, error) {
		cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13, ServerName: env("LOAD_NODEGW_SERVER_NAME", "nodegw")}
		if cert != nil {
			cfg.Certificates = []tls.Certificate{*cert}
		}
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
		if err != nil {
			return nil, err
		}
		return agentv1.NewAgentServiceClient(conn), nil
	}
	anon, err := dial(nil)
	if err != nil {
		return err
	}
	var list []*nodeAgent
	for _, n := range st.Nodes {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agent"}}, key)
		if err != nil {
			return err
		}
		resp, err := anon.RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: n.Token, CsrDer: csr, AgentVersion: "0.1.0",
			Capabilities: []string{"peers.v1"}})
		if err != nil {
			return fmt.Errorf("enrol %s: %w", n.Name, err)
		}
		c := resp.GetCertificate()
		cert := &tls.Certificate{Certificate: append([][]byte{c.GetCertificateDer()}, c.GetChainDer()...), PrivateKey: key}
		cl, err := dial(cert)
		if err != nil {
			return err
		}
		serverKey := make([]byte, 32)
		_, _ = rand.Read(serverKey)
		list = append(list, &nodeAgent{node: n, client: cl, key: serverKey, peers: map[string]*peerCounters{}})
	}
	for _, na := range list {
		if _, err := na.client.Heartbeat(ctx, na.beat()); err != nil {
			return fmt.Errorf("heartbeat %s: %w", na.node.Name, err)
		}
		stream, err := na.client.Connect(ctx)
		if err != nil {
			return fmt.Errorf("connect %s: %w", na.node.Name, err)
		}
		na.stream = stream
		go na.keepConnected(ctx, stream)
		go na.loop(ctx, *usageEvery)
	}
	// Enable the nodes (enrolment is complete now).
	a := api{base: env("LOAD_API_URL", "http://api:8080")}
	admin, err := adminLogin(a, &st)
	if err != nil {
		return err
	}
	for _, na := range list {
		if _, err := a.must(200, "POST", "/api/v1/admin/nodes/"+na.node.ID+"/enable", admin, "10.254.0.1", nil); err != nil {
			return err
		}
	}
	log.Printf("%d agents connected and enabled; reporting usage every %s", len(list), *usageEvery)
	<-ctx.Done()
	for _, na := range list {
		na.mu.Lock()
		log.Printf("node %s: %d commands, %d peers, %d reconnects at the end", na.node.Name, na.commands.Load(), len(na.peers), na.reconnects.Load())
		na.mu.Unlock()
	}
	return nil
}

func (na *nodeAgent) beat() *agentv1.HeartbeatRequest {
	na.mu.Lock()
	active := len(na.peers)
	na.mu.Unlock()
	return &agentv1.HeartbeatRequest{AgentVersion: "0.1.0", EngineStatus: agentv1.EngineStatus_ENGINE_STATUS_OK,
		Capabilities: []string{"peers.v1"},
		Metrics:      &agentv1.NodeMetrics{CpuPercent: 10, MemoryUsedBytes: 1 << 29, MemoryTotalBytes: 1 << 31, ActivePeers: uint32(active), UptimeSeconds: 60}, //nolint:gosec // small
		Engine: &agentv1.EngineInfo{Kind: "amneziawg", ServerPublicKey: na.key, ListenPort: 51820, Ipv4Subnet: na.node.Subnet,
			Params: engineParams}}
}

// serve applies the Core's commands to an in-memory engine and answers each.
func (na *nodeAgent) serve(stream grpc.BidiStreamingClient[agentv1.ConnectRequest, agentv1.ConnectResponse]) {
	for {
		cmd, err := stream.Recv()
		if err != nil {
			return
		}
		na.commands.Add(1)
		res := &agentv1.CommandResult{CommandId: cmd.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK}
		na.mu.Lock()
		switch c := cmd.GetCommand().(type) {
		case *agentv1.ConnectResponse_EnsurePeer:
			p := c.EnsurePeer.GetPeer()
			if _, ok := na.peers[p.GetPeerId()]; !ok {
				na.peers[p.GetPeerId()] = &peerCounters{}
			}
			res.Result = &agentv1.CommandResult_EnsurePeer{EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: p.GetGeneration()}}
		case *agentv1.ConnectResponse_RevokePeer:
			_, had := na.peers[c.RevokePeer.GetPeerId()]
			delete(na.peers, c.RevokePeer.GetPeerId())
			res.Result = &agentv1.CommandResult_RevokePeer{RevokePeer: &agentv1.RevokePeerResult{Removed: had}}
		case *agentv1.ConnectResponse_Reconcile:
			r := &agentv1.ReconcileResult{}
			next := map[string]*peerCounters{}
			for _, p := range c.Reconcile.GetDesired() {
				if old, ok := na.peers[p.GetPeerId()]; ok {
					next[p.GetPeerId()] = old
				} else {
					next[p.GetPeerId()] = &peerCounters{}
				}
				r.Applied = append(r.Applied, &agentv1.AppliedPeer{PeerId: p.GetPeerId(), Generation: p.GetGeneration()})
			}
			na.peers = next
			res.Result = &agentv1.CommandResult_Reconcile{Reconcile: r}
		}
		na.mu.Unlock()
		// A failed send ends this stream; Recv then fails too and
		// keepConnected opens a new one.
		if err := na.send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Result{Result: res}}); err != nil {
			return
		}
	}
}

// loop sends heartbeats every 5 s and PeerUsage for every peer each interval
// (counters grow by about 1 MB per peer and interval).
func (na *nodeAgent) loop(ctx context.Context, every time.Duration) {
	beat := time.NewTicker(5 * time.Second)
	defer beat.Stop()
	usage := time.NewTicker(every)
	defer usage.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			if _, err := na.client.Heartbeat(ctx, na.beat()); err != nil && ctx.Err() == nil {
				log.Printf("heartbeat %s: %v", na.node.Name, err)
			}
		case <-usage.C:
			na.mu.Lock()
			na.seq++
			var samples []*agentv1.PeerUsageSample
			for id, c := range na.peers {
				c.rx += 600_000
				c.tx += 400_000
				samples = append(samples, &agentv1.PeerUsageSample{PeerId: id, RxBytes: c.rx, TxBytes: c.tx, Epoch: 1, Sequence: na.seq})
			}
			na.mu.Unlock()
			if len(samples) == 0 {
				continue
			}
			if err := na.send(&agentv1.ConnectRequest{Body: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{
				Event: &agentv1.Event_PeerUsage{PeerUsage: &agentv1.PeerUsage{Samples: samples}}}}}); err != nil && ctx.Err() == nil {
				log.Printf("usage %s: %v", na.node.Name, err)
			}
		}
	}
}
