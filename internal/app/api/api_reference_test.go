package api

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/app/api/apidoc"
	v1 "github.com/rtlbd/routevpn-core/internal/app/api/v1"
)

// updateAPIDocsEnv makes TestAPIReferenceIsInSync write the reference
// instead of comparing it (`make api-docs`).
const updateAPIDocsEnv = "ROUTEVPN_UPDATE_API_DOCS"

// generateAPIReference renders docs/api/reference from the spec and the
// router's admin and idempotency tables.
func generateAPIReference(t *testing.T) *apidoc.Result {
	t.Helper()
	spec, err := os.ReadFile(filepath.Join(repoRoot(t), "api", "openapi", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	perms := map[string]string{}
	for _, r := range v1.AdminRoutes() {
		perms[r.Method+" /api/v1/admin"+r.Pattern] = string(r.Permission)
	}
	res, err := apidoc.Generate(spec, apidoc.Options{Permissions: perms, Idempotent: v1.IdempotentRoutes()})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestAPIReferenceExamplesMatchSchemas fails when an example in the
// reference (from the spec or derived from it) does not satisfy its schema,
// or when an admin route has no permission or no spec entry.
func TestAPIReferenceExamplesMatchSchemas(t *testing.T) {
	res := generateAPIReference(t)
	for _, p := range res.Problems {
		t.Error(p)
	}
}

// TestAPIReferenceIsInSync fails when docs/api/reference differs from what
// the spec and the route tables generate. Run `make api-docs` to update it.
func TestAPIReferenceIsInSync(t *testing.T) {
	res := generateAPIReference(t)
	dir := filepath.Join(repoRoot(t), "docs", "api", "reference")

	if os.Getenv(updateAPIDocsEnv) == "1" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		old, _ := filepath.Glob(filepath.Join(dir, "*.md"))
		for _, f := range old {
			if _, keep := res.Files[filepath.Base(f)]; !keep {
				if err := os.Remove(f); err != nil {
					t.Fatal(err)
				}
			}
		}
		for name, content := range res.Files {
			if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return
	}

	var names []string
	for name := range res.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("docs/api/reference/%s is missing: run `make api-docs`", name)
			continue
		}
		if !bytes.Equal(got, res.Files[name]) {
			t.Errorf("docs/api/reference/%s is out of date: run `make api-docs`", name)
		}
	}
	existing, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	for _, f := range existing {
		if _, ok := res.Files[filepath.Base(f)]; !ok {
			t.Errorf("docs/api/reference/%s is not generated any more: run `make api-docs`", filepath.Base(f))
		}
	}
	if t.Failed() {
		t.Log("the reference is generated from api/openapi/openapi.yaml and the route tables in internal/app/api/v1; " +
			strings.TrimSpace("change those, then run `make api-docs`"))
	}
}
