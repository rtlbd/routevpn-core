package v1

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
)

// The fleet setup needs the release's AmneziaWG files and, when the release
// says its version, Agent v0.3.1 or later; the standard setup does not
// (ready is unchanged).
func TestNodeSetupFleetReady(t *testing.T) {
	base, _ := testNodeSetup(t)
	if _, err := base.ready(); err != nil {
		t.Fatalf("ready: %v", err)
	}
	// The standard release only: ready, but not for fleet.
	_, err := base.fleetReady()
	var he *httpx.Error
	if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable || he.Code != httpx.CodeServiceUnavailable ||
		!strings.Contains(he.Message, "has no amneziawg-go-linux-amd64") || !strings.Contains(he.Message, "Agent v0.3.1 or later") ||
		!strings.Contains(he.Message, "make agent-release") {
		t.Fatalf("fleetReady without the AmneziaWG files = %v", err)
	}
	if _, err := base.readyFor(nodes.SetupStandard); err != nil {
		t.Fatalf("readyFor(standard): %v", err)
	}
	if _, err := base.readyFor(nodes.SetupFleet); err == nil {
		t.Fatal("readyFor(fleet) without the AmneziaWG files")
	}

	for name, c := range map[string]struct {
		version string // "" writes no VERSION
		remove  string
		want    string // "" means ready
	}{
		"v0.3.1":                 {version: "v0.3.1"},
		"without VERSION":        {},
		"later":                  {version: "v1.0.0"},
		"pre-release of 0.3.1":   {version: "v0.3.1-rc.1"},
		"no v":                   {version: "0.4.2"},
		"not a tag: not checked": {version: "dev-build"},
		"v0.3.0":                 {version: "v0.3.0", want: "the Agent release is v0.3.0"},
		"v0.2.9":                 {version: "v0.2.9", want: "the Agent release is v0.2.9"},
		"one file missing":       {version: "v0.3.1", remove: "routevpn-awg.tmpfiles.conf", want: "has no routevpn-awg.tmpfiles.conf"},
		"helper missing":         {version: "v0.3.1", remove: "routevpn-awg-helper.sh", want: "has no routevpn-awg-helper.sh"},
	} {
		t.Run(name, func(t *testing.T) {
			s := base
			s.AgentDir = testFleetAgentDir(t, c.version)
			if c.remove != "" {
				if err := os.Remove(filepath.Join(s.AgentDir, c.remove)); err != nil {
					t.Fatal(err)
				}
			}
			ca, err := s.fleetReady()
			if c.want == "" {
				if err != nil || len(ca) == 0 {
					t.Fatalf("fleetReady: %v", err)
				}
				return
			}
			if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable || !strings.Contains(he.Message, c.want) ||
				!strings.HasPrefix(he.Message, "fleet node setup is not available: ") {
				t.Fatalf("fleetReady = %v, want 503 with %q", err, c.want)
			}
			if _, err := s.ready(); err != nil {
				t.Fatalf("the standard setup is affected: %v", err)
			}
		})
	}
	// A setup that is not configured says so first.
	s := base
	s.PublicURL = ""
	if _, err := s.fleetReady(); err == nil || !strings.Contains(err.Error(), "PUBLIC_URL") {
		t.Fatalf("fleetReady not configured: %v", err)
	}
}

func TestNodeSetupFleetProblem(t *testing.T) {
	s, _ := testNodeSetup(t)
	if err := s.FleetProblem(); err == nil || !strings.Contains(err.Error(), "fleet node setup is not available") {
		t.Fatalf("standard release only: %v", err)
	}
	s.AgentDir = testFleetAgentDir(t, "v0.3.1")
	if err := s.FleetProblem(); err != nil {
		t.Fatalf("fleet release: %v", err)
	}
	// Not configured, or broken for every kind: Problem reports it.
	s.PublicURL = ""
	if err := s.FleetProblem(); err != nil {
		t.Fatalf("setup off: %v", err)
	}
	s, _ = testNodeSetup(t)
	s.GatewayAddr = ""
	if err := s.FleetProblem(); err != nil {
		t.Fatalf("broken setup: %v", err)
	}
}

func TestNodeSetupManifest(t *testing.T) {
	id := uuid.MustParse("0194d3c0-0000-7000-8000-000000000001")
	exp := time.Date(2026, 12, 21, 10, 0, 0, 0, time.FixedZone("x", 3600))
	std := manifest(&nodes.InstallTarget{NodeID: id, Kind: nodes.SetupStandard, VPNPort: 443,
		Subnet: netip.MustParsePrefix("10.64.0.0/16"), ExpiresAt: exp})
	if want := "NODE_ID=" + id.String() + "\nKIND=standard\nVPN_PORT=443\nIPV4_POOL=10.64.0.0/16\nEXPIRES_AT=2026-12-21T09:00:00Z\n"; std != want {
		t.Fatalf("standard manifest:\n%s\nwant\n%s", std, want)
	}
	fl := manifest(&nodes.InstallTarget{NodeID: id, Kind: nodes.SetupFleet, VPNPort: 8443, Subnet: netip.MustParsePrefix("10.200.0.0/16"),
		ExpiresAt: exp})
	if want := "NODE_ID=" + id.String() + "\nKIND=fleet\nVPN_PORT=8443\nFLEET_SUBNET=10.200.0.0/16\nEXPIRES_AT=2026-12-21T09:00:00Z\n"; fl != want {
		t.Fatalf("fleet manifest:\n%s\nwant\n%s", fl, want)
	}
}

func TestNodeSetupRequestKind(t *testing.T) {
	str := func(s string) *string { return &s }
	for in, want := range map[*string]nodes.SetupKind{nil: nodes.SetupStandard, str("standard"): nodes.SetupStandard, str("fleet"): nodes.SetupFleet} {
		if got, err := (nodeSetupRequest{Kind: in}).kind(); err != nil || got != want {
			t.Fatalf("kind %v: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "Fleet", "awg", "xui", "fleet "} {
		_, err := (nodeSetupRequest{Kind: str(bad)}).kind()
		var he *httpx.Error
		if !errors.As(err, &he) || he.Status != http.StatusUnprocessableEntity || len(he.Details) != 1 || he.Details[0].Field != "kind" {
			t.Fatalf("kind %q: %v", bad, err)
		}
	}
}

// The served script holds both branches; the fleet one installs the Agent
// with --engine awg and never a 3x-ui or host firewall option.
func TestNodeSetupScriptFleetBranch(t *testing.T) {
	s, _ := testNodeSetup(t)
	rec := get(t, setupRouter(s), "/script", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	script := rec.Body.String()
	for _, want := range []string{
		"kind=$(setting KIND)",
		`[ "$subnet" = 10.200.0.0/16 ] ||`,
		`[ "$port" != 51820 ] ||`,
		`[ "$os_id $os_ver" = "debian 13" ] ||`,
		"for c in nft ip modprobe; do",
		"DEBIAN_FRONTEND=noninteractive apt-get -q update ||",
		"DEBIAN_FRONTEND=noninteractive apt-get -q install -y --no-install-recommends nftables iproute2 kmod ||",
		`files="amneziawg-go-linux-$arch routevpn-awg@.service routevpn-netbase.service routevpn-awg-helper.sh routevpn-awg.tmpfiles.conf"`,
		`set -- --engine awg --core "$GATEWAY" --ca-file "$work/core-ca.pem" --token-file "$work/token" \` + "\n" + `    --awg "rvawg0:$port:$subnet"` + "\n",
		// The standard branch is unchanged.
		`set -- --core "$GATEWAY" --ca-file "$work/core-ca.pem" --token-file "$work/token" \` + "\n" +
			`    --install-xui --secure-panel --inbound "$port:$pool" --open-firewall` + "\n",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	for _, f := range awgFiles {
		if strings.HasSuffix(f, "-amd64") || strings.HasSuffix(f, "-arm64") {
			continue
		}
		if !strings.Contains(script, " "+f) {
			t.Errorf("the script does not download %s", f)
		}
	}
	for _, never := range []string{"--allow-host-firewall", "--uplink"} {
		if strings.Contains(script, never) {
			t.Errorf("the script passes %s", never)
		}
	}
}

// --- running the served script against a stand-in Core -----------------------

// scriptRun is one run of the served setup script with stand-ins for
// curl, apt-get, id and systemctl, and a fixture os-release; nothing on the
// host is changed.
type scriptRun struct {
	out     string
	err     error
	fetched []string // URL paths after /api/v1/node-setup/
	args    []string // install.sh's arguments; nil if it did not run
	apt     []string // apt-get calls
}

type scriptCase struct {
	manifest  string
	osRelease string
	// tools are nft, ip and modprobe stand-ins present before apt-get.
	tools   []string
	aptFail bool
}

const testToken = "rvn_enrol_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"

// testRelease writes a release whose install.sh records its arguments.
func testRelease(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"install.sh":             "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGS_LOG\"\n",
		"routevpn-agent.service": "[Unit]\n",
	}
	for _, f := range append(slices.Clone(agentFiles), awgFiles...) {
		if _, ok := files[f]; !ok && f != "SHA256SUMS" {
			files[f] = f + "\n"
		}
	}
	var sums strings.Builder
	for _, f := range slices.Sorted(maps.Keys(files)) {
		h := sha256.Sum256([]byte(files[f]))
		sums.WriteString(hex.EncodeToString(h[:]) + "  " + f + "\n")
		if err := os.WriteFile(filepath.Join(dir, f), []byte(files[f]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

const fakeCurl = `#!/bin/sh
out='' url=''
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift 2 ;;
    -H|--proto|--retry|--retry-delay) shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
path=${url#*/api/v1/node-setup/}
printf '%s\n' "$path" >> "$CURL_LOG"
case "$path" in
  manifest) src=$FAKE_MANIFEST ;;
  files/*) src=$FAKE_RELEASE/${path#files/} ;;
  *) exit 22 ;;
esac
[ -f "$src" ] || exit 22
cat "$src" > "$out"
`

// fakeApt logs its arguments; "install" makes nft, ip and modprobe
// appear, unless APT_FAIL is set.
const fakeApt = `#!/bin/sh
printf '%s\n' "$*" >> "$APT_LOG"
[ -z "$APT_FAIL" ] || exit 100
[ "$DEBIAN_FRONTEND" = noninteractive ] || exit 99
case "$*" in
  *install*) for c in nft ip modprobe; do printf '#!/bin/sh\n' > "$BIN/$c"; chmod +x "$BIN/$c"; done ;;
esac
`

// systemTool finds a tool in the system's directories first (a wrapper
// earlier in PATH, such as a sandbox's guard, is not the tool).
func systemTool(name string) (string, error) {
	for _, dir := range []string{"/usr/bin", "/bin"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return exec.LookPath(name)
}

func runScript(t *testing.T, script string, c scriptCase) scriptRun {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the setup script runs on Linux")
	}
	work := t.TempDir()
	bin := filepath.Join(work, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Only these host tools; nft, ip and modprobe only as stand-ins.
	for _, tool := range []string{"sh", "sed", "awk", "head", "sha256sum", "mktemp", "rm", "mkdir", "cat", "uname", "tr", "chmod"} {
		p, err := systemTool(tool)
		if err != nil {
			t.Skipf("%s is not installed", tool)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("curl", fakeCurl)
	write("apt-get", fakeApt)
	write("id", "#!/bin/sh\necho 0\n")
	write("systemctl", "#!/bin/sh\nexit 0\n")
	for _, tool := range c.tools {
		write(tool, "#!/bin/sh\n")
	}
	osRelease := filepath.Join(work, "os-release")
	if err := os.WriteFile(osRelease, []byte(c.osRelease), 0o600); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(work, "manifest")
	if err := os.WriteFile(man, []byte(c.manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(work, "setup.sh")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(script, "/etc/os-release", osRelease)), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := map[string]string{"CURL_LOG": filepath.Join(work, "curl.log"), "ARGS_LOG": filepath.Join(work, "args.log"),
		"APT_LOG": filepath.Join(work, "apt.log")}
	cmd := exec.Command(filepath.Join(bin, "sh"), path, testToken)
	cmd.Env = []string{"PATH=" + bin, "BIN=" + bin, "FAKE_MANIFEST=" + man, "FAKE_RELEASE=" + testRelease(t)}
	if c.aptFail {
		cmd.Env = append(cmd.Env, "APT_FAIL=1")
	}
	for k, v := range logs {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	lines := func(file string) []string {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	return scriptRun{out: string(out), err: err, fetched: lines(logs["CURL_LOG"]), args: lines(logs["ARGS_LOG"]), apt: lines(logs["APT_LOG"])}
}

// TestNodeSetupScriptRuns runs the served script on stand-ins: the
// standard branch (with and without KIND) downloads and runs exactly what
// it did before; the fleet branch checks the subnet, the port and Debian 13
// before it downloads anything, installs nftables, iproute2 and kmod with
// apt-get when a tool is missing, downloads the AmneziaWG files and runs
// install.sh --engine awg.
func TestNodeSetupScriptRuns(t *testing.T) {
	s, _ := testNodeSetup(t)
	s.GatewayServerName = "gw.example.com"
	rec := get(t, setupRouter(s), "/script", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	script := rec.Body.String()
	var arch string
	switch runtime.GOARCH {
	case "amd64":
		arch = "amd64"
	case "arm64":
		arch = "arm64"
	default:
		t.Skipf("the script does not support %s", runtime.GOARCH)
	}
	debian := "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nVERSION_ID=\"13\"\nID=debian\n"
	ubuntu := "NAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nID=ubuntu\n"
	head := "NODE_ID=0194d3c0-0000-7000-8000-000000000001\n"
	tail := "EXPIRES_AT=2026-12-21T10:00:00Z\n"
	standardFiles := []string{"manifest", "files/SHA256SUMS", "files/install.sh", "files/routevpn-agent.service", "files/routevpn-agent-linux-" + arch}
	fleetFiles := append(slices.Clone(standardFiles), "files/amneziawg-go-linux-"+arch, "files/routevpn-awg@.service",
		"files/routevpn-netbase.service", "files/routevpn-awg-helper.sh", "files/routevpn-awg.tmpfiles.conf")
	allTools := []string{"nft", "ip", "modprobe"}

	t.Run("standard", func(t *testing.T) {
		for name, m := range map[string]string{
			"KIND=standard": head + "KIND=standard\nVPN_PORT=443\nIPV4_POOL=10.64.0.0/16\n" + tail,
			"without KIND":  head + "VPN_PORT=443\nIPV4_POOL=10.64.0.0/16\n" + tail,
		} {
			r := runScript(t, script, scriptCase{manifest: m, osRelease: ubuntu})
			if r.err != nil {
				t.Fatalf("%s: %v\n%s", name, r.err, r.out)
			}
			if !slices.Equal(r.fetched, standardFiles) {
				t.Fatalf("%s: fetched %v", name, r.fetched)
			}
			if len(r.args) != 13 || strings.Join(r.args[:2], " ") != "--core vpn.example.com:9443" || r.args[2] != "--ca-file" ||
				r.args[4] != "--token-file" || strings.Join(r.args[6:], " ") != "--install-xui --secure-panel --inbound 443:10.64.0.0/16 --open-firewall --server-name gw.example.com" {
				t.Fatalf("%s: install.sh %q", name, r.args)
			}
			if r.apt != nil || !strings.Contains(r.out, "VPN port 443/udp, tunnel subnet 10.64.0.0/16") ||
				!strings.Contains(r.out, "enables it when the test passes") {
				t.Fatalf("%s: apt %v, output\n%s", name, r.apt, r.out)
			}
		}
	})

	t.Run("refused before any download", func(t *testing.T) {
		for name, c := range map[string]struct {
			sc   scriptCase
			want string
		}{
			"unknown kind":     {scriptCase{manifest: head + "KIND=mesh\nVPN_PORT=443\nIPV4_POOL=10.64.0.0/16\n" + tail, osRelease: debian}, "does not know"},
			"fleet subnet":     {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=443\nFLEET_SUBNET=10.201.0.0/16\n" + tail, osRelease: debian}, "invalid fleet subnet"},
			"no fleet subnet":  {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=443\nIPV4_POOL=10.200.0.0/16\n" + tail, osRelease: debian}, "invalid fleet subnet"},
			"port 51820":       {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=51820\nFLEET_SUBNET=10.200.0.0/16\n" + tail, osRelease: debian}, "51820 is reserved"},
			"not Debian":       {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=443\nFLEET_SUBNET=10.200.0.0/16\n" + tail, osRelease: ubuntu}, "needs Debian 13 (this is ubuntu 24.04)"},
			"Debian 12":        {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=443\nFLEET_SUBNET=10.200.0.0/16\n" + tail, osRelease: "ID=debian\nVERSION_ID=\"12\"\n"}, "needs Debian 13"},
			"apt-get fails":    {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=443\nFLEET_SUBNET=10.200.0.0/16\n" + tail, osRelease: debian, aptFail: true}, "apt-get update failed"},
			"invalid port":     {scriptCase{manifest: head + "KIND=fleet\nVPN_PORT=44x\nFLEET_SUBNET=10.200.0.0/16\n" + tail, osRelease: debian}, "invalid VPN port"},
			"standard no pool": {scriptCase{manifest: head + "KIND=standard\nVPN_PORT=443\nFLEET_SUBNET=10.200.0.0/16\n" + tail, osRelease: debian}, "invalid address pool"},
		} {
			r := runScript(t, script, c.sc)
			if r.err == nil || !strings.Contains(r.out, c.want) {
				t.Errorf("%s: err %v, output\n%s", name, r.err, r.out)
			}
			if !slices.Equal(r.fetched, []string{"manifest"}) || r.args != nil {
				t.Errorf("%s: fetched %v, install.sh %v", name, r.fetched, r.args)
			}
		}
	})

	fleetManifest := head + "KIND=fleet\nVPN_PORT=443\nFLEET_SUBNET=10.200.0.0/16\n" + tail
	wantArgs := []string{"--engine", "awg", "--core", "vpn.example.com:9443", "--ca-file", "", "--token-file", "", "--awg",
		"rvawg0:443:10.200.0.0/16", "--server-name", "gw.example.com"}
	checkFleet := func(t *testing.T, r scriptRun) {
		t.Helper()
		if r.err != nil {
			t.Fatalf("%v\n%s", r.err, r.out)
		}
		if !slices.Equal(r.fetched, fleetFiles) {
			t.Fatalf("fetched %v", r.fetched)
		}
		got := slices.Clone(r.args)
		if len(got) == len(wantArgs) {
			got[5], got[7] = "", "" // temporary paths
		}
		if !slices.Equal(got, wantArgs) {
			t.Fatalf("install.sh %q", r.args)
		}
		if !strings.Contains(r.out, "Fleet node: AmneziaWG engine rvawg0 on VPN port 443/udp, fleet subnet 10.200.0.0/16") ||
			!strings.Contains(r.out, "adds it to the fleet") {
			t.Fatalf("output\n%s", r.out)
		}
	}
	t.Run("fleet with the tools", func(t *testing.T) {
		r := runScript(t, script, scriptCase{manifest: fleetManifest, osRelease: debian, tools: allTools})
		checkFleet(t, r)
		if r.apt != nil || strings.Contains(r.out, "apt-get") {
			t.Fatalf("apt-get ran: %v\n%s", r.apt, r.out)
		}
	})
	t.Run("fleet installs missing tools", func(t *testing.T) {
		r := runScript(t, script, scriptCase{manifest: fleetManifest, osRelease: debian, tools: []string{"nft"}})
		checkFleet(t, r)
		if !slices.Equal(r.apt, []string{"-q update", "-q install -y --no-install-recommends nftables iproute2 kmod"}) ||
			!strings.Contains(r.out, "Installing nftables, iproute2 and kmod with apt-get (missing: ip modprobe)") {
			t.Fatalf("apt-get %q\n%s", r.apt, r.out)
		}
	})
	t.Run("fleet: install.sh does not match", func(t *testing.T) {
		tampered := strings.Replace(script, `want=$(awk '$2 == "install.sh"`, `printf x >> "$work/release/install.sh"; want=$(awk '$2 == "install.sh"`, 1)
		r := runScript(t, tampered, scriptCase{manifest: fleetManifest, osRelease: debian, tools: allTools})
		if r.err == nil || !strings.Contains(r.out, "install.sh does not match SHA256SUMS") || r.args != nil {
			t.Fatalf("err %v, install.sh %v\n%s", r.err, r.args, r.out)
		}
	})
}
