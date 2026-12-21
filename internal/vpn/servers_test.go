package vpn_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/vpn"
)

// Integration tests of the server list with fleet nodes (ADR-0048 Phase
// 4). They skip without ROUTEVPN_TEST_DATABASE_URL.

// locate moves a node to a region, country and city.
func (f *fixture) locate(node uuid.UUID, region, country, city string) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET region_code = $2, country_code = $3, city = $4 WHERE id = $1`,
		node, region, country, city); err != nil {
		f.t.Fatal(err)
	}
}

// listServers renders the caller's server list as
// "region:country:city|city:load:allowed" entries, in response order.
func listServers(t *testing.T, f *fixture, svc *vpn.Service, p *authctx.Principal) string {
	t.Helper()
	list, err := svc.Servers(f.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = fmt.Sprintf("%s:%s:%s:%s:%t", s.RegionCode, s.CountryCode, strings.Join(s.Cities, "|"), s.Load, s.Allowed)
	}
	return strings.Join(out, " ")
}

// TestServersFleet: the server list adds the regions of the fleet nodes a
// fleet connect could use for the caller (FleetUsableNodes on its plan's
// tier) only when VPN_FLEET_MODE includes it; a region served by session
// and fleet nodes is one entry with the cities of both; fleet nodes that
// are in their sync hold, not opted in, unhealthy, disabled, in
// maintenance or on another tier add nothing; the plan's regions flag
// fleet regions as they flag session regions; without a subscription no
// fleet region is listed.
func TestServersFleet(t *testing.T) {
	f := newFixture(t)
	sg := f.node("sg-1", nodeOpts{})
	de := f.node("de-1", nodeOpts{region: "de", cidr: "10.67.0.0/24"})
	f.locate(de, "de", "DE", "Berlin")

	jp := f.readyFleet("fleet-jp")
	f.locate(jp, "jp", "JP", "Tokyo")
	fleetSG := f.readyFleet("fleet-sg")
	f.locate(fleetSG, "sg", "SG", "Jurong")
	// Usable but for one condition each.
	held := f.readyFleet("fleet-de-held")
	f.locate(held, "de", "DE", "Frankfurt")
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_sync SET created_at = now() - interval '5 minutes' WHERE node_id = $1`, held); err != nil {
		t.Fatal(err)
	}
	optOut := f.readyFleet("fleet-fr")
	f.locate(optOut, "fr", "FR", "Paris")
	unhealthy := f.readyFleet("fleet-us")
	f.locate(unhealthy, "us", "US", "Dallas")
	disabled := f.readyFleet("fleet-nl")
	f.locate(disabled, "nl", "NL", "Amsterdam")
	maint := f.readyFleet("fleet-it")
	f.locate(maint, "it", "IT", "Milan")
	premium := f.readyFleet("fleet-kr")
	f.locate(premium, "kr", "KR", "Seoul")
	noSnapshot := f.fleetNode("fleet-in") // no sync row, no snapshot
	f.locate(noSnapshot, "in", "IN", "Mumbai")
	for _, q := range []struct {
		sql  string
		node uuid.UUID
	}{
		{`UPDATE vpn_nodes SET fleet_enabled = false WHERE id = $1`, optOut},
		{`UPDATE vpn_node_status SET health = 'unhealthy', health_reason = 'heartbeat_missed' WHERE node_id = $1`, unhealthy},
		{`UPDATE vpn_nodes SET admin_state = 'disabled' WHERE id = $1`, disabled},
		{`UPDATE vpn_nodes SET admin_state = 'maintenance' WHERE id = $1`, maint},
		{`UPDATE vpn_nodes SET tiers = '{premium}' WHERE id = $1`, premium},
	} {
		if _, err := f.pool.Exec(f.ctx, q.sql, q.node); err != nil {
			t.Fatal(err)
		}
	}

	cust, _ := f.customer(true)
	unsub, _ := f.customer(false)
	staff := f.staff("support")
	if _, err := f.subs.Grant(f.ctx, f.boss, staff.UserID, f.planID, ""); err != nil {
		t.Fatal(err)
	}

	const sessionOnly = "de:DE:Berlin:low:true sg:SG:Singapore:low:true"
	const withFleet = "de:DE:Berlin:low:true jp:JP:Tokyo:low:true sg:SG:Jurong|Singapore:low:true"

	all := f.fleetService(provisioning.FleetModeAll)
	if got := listServers(t, f, all, cust); got != withFleet {
		t.Fatalf("mode all:\n got %s\nwant %s", got, withFleet)
	}
	// Without a subscription the fleet serves nothing (it needs the plan's
	// tier); session regions are listed, not allowed, as before.
	if got, want := listServers(t, f, all, unsub), "de:DE:Berlin:low:false sg:SG:Singapore:low:false"; got != want {
		t.Fatalf("mode all, no subscription:\n got %s\nwant %s", got, want)
	}
	for _, svc := range []*vpn.Service{f.svc, f.fleetService(provisioning.FleetModeOff)} {
		if got := listServers(t, f, svc, cust); got != sessionOnly {
			t.Fatalf("mode off:\n got %s\nwant %s", got, sessionOnly)
		}
	}
	staffMode := f.fleetService(provisioning.FleetModeStaff)
	if got := listServers(t, f, staffMode, staff); got != withFleet {
		t.Fatalf("mode staff, staff:\n got %s\nwant %s", got, withFleet)
	}
	if got := listServers(t, f, staffMode, cust); got != sessionOnly {
		t.Fatalf("mode staff, customer:\n got %s\nwant %s", got, sessionOnly)
	}

	// The plan's regions flag fleet regions as they flag session regions.
	if _, err := f.pool.Exec(f.ctx, `UPDATE subscriptions SET allowed_regions = '{sg}' WHERE user_id = $1`, cust.UserID); err != nil {
		t.Fatal(err)
	}
	if got, want := listServers(t, f, all, cust),
		"de:DE:Berlin:low:false jp:JP:Tokyo:low:false sg:SG:Jurong|Singapore:low:true"; got != want {
		t.Fatalf("plan regions:\n got %s\nwant %s", got, want)
	}

	// A fleet node past its hold joins its region's entry; once the
	// session nodes are gone the fleet alone keeps sg listed.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_sync SET created_at = now() - interval '11 minutes' WHERE node_id = $1`, held); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET admin_state = 'disabled' WHERE id = $1`, sg); err != nil {
		t.Fatal(err)
	}
	if got, want := listServers(t, f, all, staff),
		"de:DE:Berlin|Frankfurt:low:true jp:JP:Tokyo:low:true sg:SG:Jurong:low:true"; got != want {
		t.Fatalf("after the hold:\n got %s\nwant %s", got, want)
	}
}
