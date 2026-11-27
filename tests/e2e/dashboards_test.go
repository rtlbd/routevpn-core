//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDashboardQueries runs every panel query of the committed Grafana
// dashboards against the stack's Prometheus (compose profile
// "observability"; ROUTEVPN_E2E_PROMETHEUS_URL). Every query must be valid
// PromQL; queries on metrics that the e2e run always produces must also
// return data. With ROUTEVPN_E2E_GRAFANA_URL and _PASSWORD it also checks
// that Grafana provisioned every dashboard.
func TestDashboardQueries(t *testing.T) {
	promURL := strings.TrimRight(os.Getenv("ROUTEVPN_E2E_PROMETHEUS_URL"), "/")
	if promURL == "" {
		t.Skip("ROUTEVPN_E2E_PROMETHEUS_URL is not set (start the stack with --profile observability)")
	}
	files, err := filepath.Glob("../../configs/grafana/dashboards/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no dashboards: %v", err)
	}
	// Metrics every e2e run produces (other panels may legitimately be
	// empty, for example payment webhooks when no provider exists).
	mustHaveData := []string{"up{", "routevpn_http_requests_total", "routevpn_http_request_duration_seconds_bucket",
		"routevpn_db_pool_", "routevpn_jobs_queue_depth", "routevpn_periodic_runs_total", "routevpn_auth_operations_total",
		"routevpn_nodes", "routevpn_audit_chain_", "routevpn_retention_deleted_total"}
	type target struct {
		Expr string `json:"expr"`
	}
	type panelT struct {
		Title   string   `json:"title"`
		Type    string   `json:"type"`
		Targets []target `json:"targets"`
	}
	type dash struct {
		UID    string   `json:"uid"`
		Title  string   `json:"title"`
		Panels []panelT `json:"panels"`
	}
	uids := map[string]bool{}
	queries := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d dash
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if d.UID == "" || uids[d.UID] {
			t.Fatalf("%s: missing or duplicate uid %q", f, d.UID)
		}
		uids[d.UID] = true
		for _, p := range d.Panels {
			if p.Type == "row" {
				continue
			}
			if len(p.Targets) == 0 {
				t.Errorf("%s / %s: no queries", d.Title, p.Title)
			}
			for _, tg := range p.Targets {
				queries++
				resp, err := client.Get(promURL + "/api/v1/query?query=" + url.QueryEscape(tg.Expr))
				if err != nil {
					t.Fatal(err)
				}
				var out struct {
					Status string `json:"status"`
					Error  string `json:"error"`
					Data   struct {
						Result []json.RawMessage `json:"result"`
					} `json:"data"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&out)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK || out.Status != "success" {
					t.Errorf("%s / %s: %q: %d %s", d.Title, p.Title, tg.Expr, resp.StatusCode, out.Error)
					continue
				}
				for _, m := range mustHaveData {
					if strings.Contains(tg.Expr, m) && len(out.Data.Result) == 0 {
						t.Errorf("%s / %s: %q returned no data", d.Title, p.Title, tg.Expr)
						break
					}
				}
			}
		}
	}
	t.Logf("%d dashboards, %d queries", len(files), queries)

	grafana := strings.TrimRight(os.Getenv("ROUTEVPN_E2E_GRAFANA_URL"), "/")
	if grafana == "" {
		return
	}
	req, _ := http.NewRequest(http.MethodGet, grafana+"/api/search?tag=routevpn", nil)
	req.SetBasicAuth("admin", os.Getenv("ROUTEVPN_E2E_GRAFANA_PASSWORD"))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var found []struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&found); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("grafana search: %d %v", resp.StatusCode, err)
	}
	got := map[string]bool{}
	for _, f := range found {
		got[f.UID] = true
	}
	for uid := range uids {
		if !got[uid] {
			t.Errorf("grafana did not provision %s", uid)
		}
	}
}
