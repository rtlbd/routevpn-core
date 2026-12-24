package api

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"

	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
)

// TestResellerKeyScopesMatchSpec keeps what an API key needs per endpoint
// (v1.ResellerRoutes) equal to the spec's resellerKey requirement, and
// checks that no other operation accepts a key.
func TestResellerKeyScopesMatchSpec(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]yaml.Node `yaml:"paths"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	spec := map[string]string{}
	for path, item := range doc.Paths {
		for method, node := range item {
			if method == "parameters" {
				continue
			}
			var op struct {
				Security []map[string][]string `yaml:"security"`
			}
			if err := node.Decode(&op); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			for _, req := range op.Security {
				if scopes, ok := req["resellerKey"]; ok {
					if len(scopes) != 1 {
						t.Fatalf("%s %s: resellerKey needs exactly one scope, has %v", method, path, scopes)
					}
					spec[method+" "+path] = scopes[0]
				}
			}
		}
	}
	routes := v1.ResellerRoutes()
	if len(routes) < 19 {
		t.Fatalf("only %d reseller routes", len(routes))
	}
	for _, r := range routes {
		op := map[string]string{"GET": "get", "POST": "post"}[r.Method] + " /api/v1/reseller" + r.Pattern
		if spec[op] != r.KeyScope {
			t.Errorf("%s: the router asks a key for %q, the spec for %q", op, r.KeyScope, spec[op])
		}
		delete(spec, op)
	}
	for op := range spec {
		t.Errorf("%s: the spec accepts an API key, the router does not", op)
	}
}
