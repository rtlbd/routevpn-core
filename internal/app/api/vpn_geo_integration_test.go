package api

import (
	"context"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/admin"
)

// TestVPNConnectAutoHTTP: region_code "auto" is accepted, and in geo mode
// the Cloudflare location headers steer the placement (ADR-0040);
// country_code keeps the placement in that country.
func TestVPNConnectAutoHTTP(t *testing.T) {
	s := newStack(t, map[string]string{"SCHEDULER_AUTO_MODE": "geo"})
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	_, cust, _ := s.signUp("cust")
	custID := s.do("GET", "/api/v1/profile", cust, nil).data()["id"].(string)

	// Two nodes far apart. IP literals as public hosts: no DNS in the test.
	ctx := context.Background()
	sg := s.vpnNode("sg-1")
	us := s.vpnNode("us-1")
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE vpn_nodes SET public_host = '198.51.100.10', latitude = 1.35, longitude = 103.82 WHERE id = $1`, []any{sg}},
		{`UPDATE vpn_nodes SET public_host = '198.51.100.20', region_code = 'us-east', country_code = 'US', city = 'Ashburn',
			latitude = 39.04, longitude = -77.49 WHERE id = $1`, []any{us}},
		{`UPDATE vpn_node_engines SET ipv4_subnet = '10.51.0.0/24' WHERE node_id = $1`, []any{us}},
	} {
		if _, err := s.pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+sg+"/ip-pool", boss, map[string]string{"cidr": "10.50.0.0/24"}), 200, "")
	s.expect(s.do("PUT", "/api/v1/admin/nodes/"+us+"/ip-pool", boss, map[string]string{"cidr": "10.51.0.0/24"}), 200, "")

	plan := s.do("POST", "/api/v1/admin/plans", boss, map[string]any{"code": "vpn", "name": "VPN", "duration_days": 30, "device_limit": 10})
	s.expect(plan, 201, "")
	s.expect(s.do("POST", "/api/v1/admin/subscriptions", boss, map[string]string{"user_id": custID, "plan_id": plan.data()["id"].(string)}), 201, "")
	device := func() string {
		d := s.do("POST", "/api/v1/devices", cust, map[string]string{"name": "Phone", "platform": "android", "public_key": wgKey(t)})
		s.expect(d, 201, "")
		return d.data()["id"].(string)
	}

	for _, tc := range []struct {
		region  string
		headers map[string]string
		want    string
	}{
		// The country alone: Bangladesh's centroid is nearest Singapore.
		{"auto", map[string]string{"CF-IPCountry": "BD"}, "sg"},
		{"AUTO", map[string]string{"CF-IPCountry": "bd"}, "sg"},
		// Latitude and longitude win over the country.
		{"Auto", map[string]string{"CF-IPCountry": "BD", "cf-iplatitude": "40.71", "cf-iplongitude": "-74.01"}, "us-east"},
		{"", map[string]string{"CF-IPCountry": "US"}, "us-east"},
		// An explicit region wins over the location.
		{"sg", map[string]string{"CF-IPCountry": "US"}, "sg"},
	} {
		r := s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": device(), "region_code": tc.region}, tc.headers)
		s.expect(r, 201, "")
		if got := r.data()["server"].(map[string]any)["region_code"]; got != tc.want {
			t.Fatalf("region %q, headers %v: placed in %v, want %s", tc.region, tc.headers, got, tc.want)
		}
	}
	// A country: its servers only, whatever the location says. One device
	// (registrations are rate limited): the second country moves it.
	byCountry := device()
	for _, tc := range []struct {
		country string
		headers map[string]string
		want    string
	}{
		{"US", map[string]string{"CF-IPCountry": "BD"}, "us-east"},
		{"sg", map[string]string{"CF-IPCountry": "US"}, "sg"},
	} {
		r := s.doH("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": byCountry, "country_code": tc.country}, tc.headers)
		s.expect(r, 201, "")
		if got := r.data()["server"].(map[string]any)["region_code"]; got != tc.want {
			t.Fatalf("country %q, headers %v: placed in %v, want %s", tc.country, tc.headers, got, tc.want)
		}
	}
	for body, want := range map[[2]string][2]any{
		{"FR", ""}:   {503, "no_server_available"},
		{"USA", ""}:  {422, "validation_failed"},
		{"US", "sg"}: {422, "validation_failed"},
	} {
		r := s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": byCountry, "country_code": body[0], "region_code": body[1]})
		s.expect(r, want[0].(int), want[1].(string))
	}
	s.expect(s.do("POST", "/api/v1/vpn/connect", cust, map[string]string{"device_id": device(), "region_code": "automatic"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/vpn/connect", "", map[string]string{"device_id": device(), "region_code": "auto"}), 401, "unauthenticated")
}
