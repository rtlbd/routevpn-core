package apidoc

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

// Options carries what the spec does not say and the router does.
type Options struct {
	// Permissions maps "METHOD /api/v1/admin/..." to the permission the
	// admin route table (v1.AdminRoutes) declares for it.
	Permissions map[string]string
	// Idempotent holds the "METHOD /path" routes that honour
	// Idempotency-Key (v1.IdempotentRoutes).
	Idempotent map[string]bool
}

// Result is the generated reference.
type Result struct {
	// Files maps a file name (relative to docs/api/reference) to its content.
	Files map[string][]byte
	// Problems lists examples that do not satisfy their schema, unresolved
	// references and admin routes without a permission. It must be empty.
	Problems []string
}

// page is one Markdown file of the reference.
type page struct {
	file, title, intro string
	ops                []*operation
}

type operation struct {
	method, path, id, summary, description, tag string
	node                                        *yaml.Node
	anchor                                      string
}

var methods = []string{"get", "post", "put", "patch", "delete"}

// pathItemFields are the other Path Item fields the generator understands.
// Anything else (head, options, trace, OpenAPI 3.2's query and
// additionalOperations, $ref) would be left out of the reference silently,
// so Generate refuses it instead.
var pathItemFields = map[string]bool{"summary": true, "description": true, "parameters": true}

// adminPages groups /api/v1/admin/<resource> by page.
var adminPages = []struct {
	file, title, intro string
	resources          []string
}{
	{"admin-accounts.md", "Admin: accounts, roles and audit", "Staff management of accounts (including per-customer prices), roles and permissions, and the audit log.", []string{"users", "roles", "permissions", "audit-logs"}},
	{"admin-plans-subscriptions.md", "Admin: plans and subscriptions", "The plan catalogue and every account's subscriptions.", []string{"plans", "subscriptions"}},
	{"admin-nodes.md", "Admin: nodes", "The node fleet: adding, enrolling, engines and address pools, the VPN engine settings every managed engine runs, state changes, certificates, heartbeats, probes and decommissioning.", []string{"nodes", "vpn"}},
	{"admin-vpn.md", "Admin: devices, connections and sessions", "Fleet-wide views of devices, VPN connections (peers) and sessions.", []string{"devices", "peers", "vpn-sessions"}},
	{"admin-billing.md", "Admin: payments, wallets, invoices and ledger", "Payments (including manual ones and their review), customer top-ups, invoices and the money ledger.", []string{"payments", "invoices", "transactions", "wallet"}},
	{"admin-cards.md", "Admin: scratch cards", "Card batches (creation, two-person approval, export, PDF), single cards and card statistics.", []string{"card-batches", "cards", "card-stats"}},
	{"admin-resellers.md", "Admin: resellers", "Reseller accounts, their wallets, prices and customers.", []string{"resellers"}},
	{"admin-app.md", "Admin: mobile app", "The links, texts and pages the mobile apps show (ADR-0038, ADR-0053).", []string{"app-info", "app-pages"}},
	{"admin-backups.md", "Admin: backups and restores", "Backups, off-host destinations, the backup runner, the schedule and restores (ADR-0042).", []string{"backups"}},
	{"admin-system.md", "Admin: system", "The Core server, its processes, the database, Valkey, the Agent versions and the build, and the server's load over time (ADR-0044).", []string{"system"}},
}

// tagPages are the pages for the non-admin tags, in reading order.
var tagPages = []struct{ tag, file, title string }{
	{"Operations", "operations.md", "Operations"},
	{"Auth", "auth.md", "Authentication"},
	{"Profile", "profile.md", "Profile"},
	{"App", "app.md", "Mobile app"},
	{"Plans", "plans.md", "Plans"},
	{"Subscriptions", "subscriptions.md", "Subscriptions"},
	{"Devices", "devices.md", "Devices"},
	{"VPN", "vpn.md", "VPN"},
	{"Usage", "usage.md", "Usage"},
	{"Payments", "payments.md", "Payments and invoices"},
	{"Cards", "cards.md", "Scratch cards"},
	{"Notifications", "notifications.md", "Notifications"},
	{"Reseller", "reseller.md", "Reseller"},
	{"Nodes", "node-setup.md", "Node setup"},
}

// Generate renders the reference from the OpenAPI document b.
func Generate(b []byte, opt Options) (*Result, error) {
	sp, err := parseSpec(b)
	if err != nil {
		return nil, err
	}
	pages, err := sp.pages()
	if err != nil {
		return nil, err
	}
	res := &Result{Files: map[string][]byte{}}
	for _, p := range pages {
		res.Files[p.file] = []byte(sp.renderPage(p, opt))
	}
	res.Files["README.md"] = []byte(sp.renderIndex(pages, opt))
	for key := range opt.Permissions {
		if !sp.hasOperation(key) {
			sp.problem("admin route %s is not in the OpenAPI document", key)
		}
	}
	res.Problems = sp.problems
	return res, nil
}

func (sp *spec) hasOperation(key string) bool {
	method, path, _ := strings.Cut(key, " ")
	return get(get(get(sp.root, "paths"), path), strings.ToLower(method)) != nil
}

// pages sorts every operation onto its page, keeping the spec's order.
func (sp *spec) pages() ([]*page, error) {
	byFile := map[string]*page{}
	var order []*page
	newPage := func(file, title, intro string) *page {
		p := &page{file: file, title: title, intro: intro}
		byFile[file] = p
		order = append(order, p)
		return p
	}
	tagIntro := map[string]string{}
	if tags := get(sp.root, "tags"); tags != nil {
		for _, t := range tags.Content {
			tagIntro[str(t, "name")] = strings.TrimSpace(str(t, "description"))
		}
	}
	for _, t := range tagPages {
		newPage(t.file, t.title, tagIntro[t.tag])
	}
	adminFile := map[string]string{}
	for _, a := range adminPages {
		newPage(a.file, a.title, a.intro)
		for _, r := range a.resources {
			adminFile[r] = a.file
		}
	}
	tagFile := map[string]string{}
	for _, t := range tagPages {
		tagFile[t.tag] = t.file
	}

	for _, pp := range pairs(get(sp.root, "paths")) {
		path := pp[0].Value
		for _, f := range pairs(pp[1]) {
			if k := f[0].Value; !pathItemFields[k] && !slices.Contains(methods, k) {
				return nil, fmt.Errorf("apidoc: %s: path item field %q is not supported by the reference generator", path, k)
			}
		}
		for _, m := range methods {
			n := get(pp[1], m)
			if n == nil {
				continue
			}
			op := &operation{
				method: strings.ToUpper(m), path: path, node: n,
				id: str(n, "operationId"), summary: strings.TrimSpace(str(n, "summary")),
				description: strings.TrimSpace(str(n, "description")),
			}
			if tags := get(n, "tags"); tags != nil && len(tags.Content) > 0 {
				op.tag = tags.Content[0].Value
			}
			if op.summary == "" {
				op.summary = op.method + " " + path
			}
			file := tagFile[op.tag]
			if rest, ok := strings.CutPrefix(path, "/api/v1/admin/"); ok {
				res, _, _ := strings.Cut(rest, "/")
				if file = adminFile[res]; file == "" {
					return nil, fmt.Errorf("apidoc: no reference page for admin resource %q (%s %s): add it to adminPages", res, op.method, path)
				}
			}
			if file == "" {
				return nil, fmt.Errorf("apidoc: no reference page for tag %q (%s %s): add it to tagPages", op.tag, op.method, path)
			}
			byFile[file].ops = append(byFile[file].ops, op)
		}
	}
	var out []*page
	for _, p := range order {
		if len(p.ops) == 0 {
			continue
		}
		used := map[string]int{}
		for _, op := range p.ops {
			op.anchor = anchor(op.summary, used)
		}
		out = append(out, p)
	}
	return out, nil
}

const generatedNote = "<!-- Generated from api/openapi/openapi.yaml by `make api-docs`. Do not edit by hand. -->\n\n"

func (sp *spec) renderPage(p *page, opt Options) string {
	var b strings.Builder
	b.WriteString(generatedNote)
	fmt.Fprintf(&b, "# %s\n\n", p.title)
	if p.intro != "" {
		b.WriteString(p.intro + "\n\n")
	}
	b.WriteString("Conventions, authentication and how to run the examples: [the reference index](README.md).\n\n")
	b.WriteString("| Method | Path | Summary |\n|---|---|---|\n")
	for _, op := range p.ops {
		fmt.Fprintf(&b, "| `%s` | `%s` | [%s](#%s) |\n", op.method, op.path, cell(op.summary), op.anchor)
	}
	for _, op := range p.ops {
		b.WriteString("\n")
		sp.renderOperation(&b, op, opt)
	}
	return b.String()
}

func (sp *spec) renderOperation(b *strings.Builder, op *operation, opt Options) {
	key := op.method + " " + op.path
	fmt.Fprintf(b, "## %s\n\n", op.summary)
	fmt.Fprintf(b, "`%s %s`\n\n", op.method, op.path)

	b.WriteString("| | |\n|---|---|\n")
	fmt.Fprintf(b, "| Authentication | %s |\n", sp.authText(op))
	if strings.HasPrefix(op.path, "/api/v1/admin/") {
		perm := opt.Permissions[key]
		if perm == "" {
			sp.problem("%s: no permission in the admin route table", key)
			perm = "?"
		}
		fmt.Fprintf(b, "| Permission | `%s` |\n", perm)
	}
	if opt.Idempotent[key] {
		b.WriteString("| Idempotency-Key | Supported: a retry with the same key returns the first answer ([conventions](../api-conventions.md#idempotency)) |\n")
	}
	fmt.Fprintf(b, "| Operation ID | `%s` |\n\n", op.id)
	if op.description != "" {
		b.WriteString(op.description + "\n\n")
	}

	params := sp.parameters(op)
	if len(params) > 0 {
		b.WriteString("### Parameters\n\n| Name | In | Type | Required | Description |\n|---|---|---|---|---|\n")
		for _, prm := range params {
			req := "no"
			if prm.required {
				req = "yes"
			}
			fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n", prm.name, prm.in, sp.typeText(prm.schema), req, cell(prm.description))
		}
		b.WriteString("\n")
	}

	body, bodySchema, bodyType := sp.requestBody(op)
	if bodySchema != nil && bodyType == "application/json" {
		sh := sp.objectShape(bodySchema)
		if len(sh.props) > 0 {
			b.WriteString("### Request body\n\n| Field | Type | Required | Description |\n|---|---|---|---|\n")
			for _, p := range sh.props {
				req := "no"
				if sh.required[p[0].Value] {
					req = "yes"
				}
				ps, _ := sp.deref(p[1])
				fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n", p[0].Value, sp.typeText(p[1]), req, cell(str(ps, "description")))
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("### Example request\n\n```bash\n")
	b.WriteString(sp.curl(op, params, body, bodyType, opt.Idempotent[key]))
	b.WriteString("\n```\n\n")

	sp.renderResponses(b, op)
}

type param struct {
	name, in, description string
	required              bool
	schema                *yaml.Node
	example               any
}

// parameters lists path, query and header parameters with an example each.
func (sp *spec) parameters(op *operation) []param {
	var out []param
	seen := map[string]bool{}
	pathItem := get(get(sp.root, "paths"), op.path)
	for _, list := range []*yaml.Node{get(op.node, "parameters"), get(pathItem, "parameters")} {
		if list == nil {
			continue
		}
		for _, raw := range list.Content {
			p, _ := sp.deref(raw)
			if p == nil {
				continue
			}
			k := str(p, "in") + ":" + str(p, "name")
			if seen[k] {
				continue
			}
			seen[k] = true
			prm := param{
				name: str(p, "name"), in: str(p, "in"), description: strings.TrimSpace(str(p, "description")),
				required: str(p, "required") == "true" || str(p, "in") == "path", schema: get(p, "schema"),
			}
			if prm.schema != nil {
				var ex any
				switch {
				case get(p, "example") != nil:
					ex = value(get(p, "example"))
				case prm.in == "header" && prm.name == "Idempotency-Key":
					ex = "$(uuidgen)"
				default:
					ex = sp.newGenerator(true).example(prm.schema, snake(prm.name), "")
				}
				if prm.name != "Idempotency-Key" {
					for _, e := range sp.validate(ex, prm.schema, op.method+" "+op.path+" "+prm.in+" "+prm.name) {
						sp.problem("%s", e)
					}
				}
				prm.example = ex
			}
			out = append(out, prm)
		}
	}
	return out
}

func (sp *spec) requestBody(op *operation) (example any, schema *yaml.Node, contentType string) {
	rb, _ := sp.deref(get(op.node, "requestBody"))
	if rb == nil {
		return nil, nil, ""
	}
	// The reference shows the first media type; every request body in the
	// spec has exactly one.
	content := pairs(get(rb, "content"))
	if len(content) == 0 {
		return nil, nil, ""
	}
	media := content[0][1]
	contentType = content[0][0].Value
	schema = get(media, "schema")
	switch {
	case get(media, "example") != nil:
		example = value(get(media, "example"))
	case len(pairs(get(media, "examples"))) > 0:
		ex, _ := sp.deref(pairs(get(media, "examples"))[0][1])
		example = value(get(ex, "value"))
	case schema != nil:
		example = sp.newGenerator(true).example(schema, "", op.id)
	}
	if contentType == "application/json" && schema != nil {
		for _, e := range sp.validate(example, schema, op.method+" "+op.path+" request") {
			sp.problem("%s", e)
		}
	}
	return example, schema, contentType
}

func (sp *spec) curl(op *operation, params []param, body any, bodyType string, idempotent bool) string {
	path := op.path
	var query []string
	var headers []string
	for _, p := range params {
		v := fmt.Sprint(jsonScalar(p.example))
		switch p.in {
		case "path":
			path = strings.ReplaceAll(path, "{"+p.name+"}", v)
		case "query":
			if p.required {
				query = append(query, p.name+"="+v)
			}
		case "header":
			if p.name == "Idempotency-Key" && idempotent {
				headers = append(headers, `-H "Idempotency-Key: $(uuidgen)"`)
			}
		}
	}
	url := "$API" + path
	if len(query) > 0 {
		url += "?" + strings.Join(query, "&")
	}
	lines := []string{fmt.Sprintf(`curl -sS -X %s "%s"`, op.method, url)}
	switch sp.authKind(op) {
	case "bearer":
		lines = append(lines, `-H "Authorization: Bearer $TOKEN"`)
	case "setup":
		lines = append(lines, `-H "Authorization: Bearer $SETUP_TOKEN"`)
	}
	lines = append(lines, headers...)
	if body != nil && bodyType == "application/json" {
		lines = append(lines, `-H "Content-Type: application/json"`)
		lines = append(lines, "-d '"+strings.ReplaceAll(marshal(body), "'", `'\''`)+"'")
	}
	return strings.Join(lines, " \\\n  ")
}

func jsonScalar(v any) any {
	switch x := v.(type) {
	case nil:
		return ""
	case string, bool, int64, float64:
		return x
	}
	return marshal(v)
}

func (sp *spec) renderResponses(b *strings.Builder, op *operation) {
	type errRow struct{ code, desc string }
	var errs []errRow
	first := true
	for _, rp := range pairs(get(op.node, "responses")) {
		code := rp[0].Value
		r, _ := sp.deref(rp[1])
		desc := strings.TrimSpace(str(r, "description"))
		if !strings.HasPrefix(code, "2") {
			errs = append(errs, errRow{code, desc})
			continue
		}
		if first {
			b.WriteString("### Example response\n\n")
			first = false
		}
		content := pairs(get(r, "content"))
		if len(content) == 0 {
			fmt.Fprintf(b, "`%s %s`: %s No body.\n\n", code, statusText(code), sentence(desc))
			continue
		}
		ct, media := content[0][0].Value, content[0][1]
		schema := get(media, "schema")
		var ex any
		switch {
		case get(media, "example") != nil:
			ex = value(get(media, "example"))
		case len(pairs(get(media, "examples"))) > 0:
			exn, _ := sp.deref(pairs(get(media, "examples"))[0][1])
			ex = value(get(exn, "value"))
		case schema != nil && ct == "application/json":
			ex = sp.newGenerator(false).example(schema, "", "")
		}
		fmt.Fprintf(b, "`%s %s` (`%s`): %s\n\n", code, statusText(code), ct, sentence(desc))
		if ct != "application/json" {
			if s, ok := ex.(string); ok && s != "" {
				fmt.Fprintf(b, "```text\n%s\n```\n\n", strings.TrimRight(s, "\n"))
			}
			continue
		}
		if schema != nil {
			for _, e := range sp.validate(ex, schema, op.method+" "+op.path+" response "+code) {
				sp.problem("%s", e)
			}
		}
		fmt.Fprintf(b, "```json\n%s\n```\n\n", marshal(ex))
	}
	if len(errs) > 0 {
		b.WriteString("### Errors\n\n| Status | When |\n|---|---|\n")
		for _, e := range errs {
			fmt.Fprintf(b, "| `%s %s` | %s |\n", e.code, statusText(e.code), cell(e.desc))
		}
		b.WriteString("\nError bodies use the [error envelope](README.md#errors); codes are listed in [error-codes.md](../error-codes.md).\n")
	}
}

// authKind is "none", "bearer" or "setup".
func (sp *spec) authKind(op *operation) string {
	sec := get(op.node, "security")
	if sec == nil {
		sec = get(sp.root, "security")
	}
	if sec == nil || len(sec.Content) == 0 {
		return "none"
	}
	for _, req := range sec.Content {
		for _, p := range pairs(req) {
			if p[0].Value == "nodeSetupToken" {
				return "setup"
			}
		}
	}
	return "bearer"
}

// keyScope is what a reseller API key needs for the operation, or "" when
// it takes none.
func (sp *spec) keyScope(op *operation) string {
	sec := get(op.node, "security")
	if sec == nil {
		return ""
	}
	for _, req := range sec.Content {
		for _, p := range pairs(req) {
			if p[0].Value == "resellerKey" && len(p[1].Content) == 1 {
				return p[1].Content[0].Value
			}
		}
	}
	return ""
}

func (sp *spec) authText(op *operation) string {
	switch sp.authKind(op) {
	case "none":
		return "None (public)"
	case "setup":
		return "Node setup token (`Authorization: Bearer <token>`), issued with the setup command"
	}
	switch {
	case strings.HasPrefix(op.path, "/api/v1/admin/"):
		return "Bearer access token of a staff account with two-factor authentication ([access requirements](../endpoint-reference.md#access-requirements))"
	case strings.HasPrefix(op.path, "/api/v1/reseller/"):
		if scope := sp.keyScope(op); scope != "" {
			return "Bearer access token of a reseller account, or a reseller API key (`rvk_…`) with the permission `" + scope + "`"
		}
		return "Bearer access token of a reseller account (no API key)"
	}
	return "Bearer access token"
}

// typeText describes a schema briefly: "string (uuid)", "array of Node".
func (sp *spec) typeText(s *yaml.Node) string {
	s, name := sp.deref(s)
	if s == nil {
		return ""
	}
	if name != "" && get(s, "enum") == nil && len(types(s)) > 0 && !has(types(s), "string") && !has(types(s), "integer") {
		return name
	}
	if e := get(s, "enum"); e != nil {
		var vals []string
		for _, c := range e.Content {
			vals = append(vals, "`"+c.Value+"`")
		}
		return "enum: " + strings.Join(vals, ", ")
	}
	t := types(s)
	var parts []string
	for _, x := range t {
		if x != "null" {
			parts = append(parts, x)
		}
	}
	out := strings.Join(parts, " or ")
	if out == "" {
		switch {
		case get(s, "oneOf") != nil, get(s, "anyOf") != nil:
			out = "one of several shapes"
		case get(s, "properties") != nil, get(s, "allOf") != nil:
			out = "object"
		}
		if name != "" {
			out = name
		}
	}
	if out == "array" {
		if items, iname := sp.deref(get(s, "items")); items != nil {
			if iname != "" {
				out = "array of " + iname
			} else if it := types(items); len(it) > 0 {
				out = "array of " + strings.Join(it, " or ")
			}
		}
	}
	if f := str(s, "format"); f != "" {
		out += " (" + f + ")"
	}
	if has(t, "null") {
		out += ", nullable"
	}
	return out
}

func (sp *spec) renderIndex(pages []*page, opt Options) string {
	var b strings.Builder
	b.WriteString(generatedNote)
	b.WriteString(strings.ReplaceAll(indexIntro, "{openapi}", str(sp.root, "openapi")))
	total := 0
	for _, p := range pages {
		total += len(p.ops)
	}
	fmt.Fprintf(&b, "\n## All endpoints (%d)\n", total)
	for _, p := range pages {
		fmt.Fprintf(&b, "\n### [%s](%s)\n\n| Method | Path | Summary | Access |\n|---|---|---|---|\n", p.title, p.file)
		for _, op := range p.ops {
			access := map[string]string{"none": "public", "setup": "node setup token", "bearer": "signed in"}[sp.authKind(op)]
			if perm := opt.Permissions[op.method+" "+op.path]; perm != "" {
				access = "`" + perm + "`"
			} else if strings.HasPrefix(op.path, "/api/v1/reseller/") {
				access = "reseller"
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | [%s](%s#%s) | %s |\n", op.method, op.path, cell(op.summary), p.file, op.anchor, access)
		}
	}
	if errEx := sp.errorExample(); errEx != "" {
		b.WriteString("\n## Errors\n\nEvery error uses the same envelope ([ADR-0010](../../architecture/architecture-decisions/0010-api-envelope-and-error-model.md)). `code` is stable and listed in [error-codes.md](../error-codes.md); `message` is for people and must not be parsed; `details` lists invalid fields on `422 validation_failed`.\n\n```json\n")
		b.WriteString(errEx)
		b.WriteString("\n```\n")
	}
	return b.String()
}

func (sp *spec) errorExample() string {
	s := sp.lookup("#/components/schemas/Error")
	if s == nil {
		return ""
	}
	ex := sp.newGenerator(false).example(s, "", "")
	for _, e := range sp.validate(ex, s, "Error example") {
		sp.problem("%s", e)
	}
	return marshal(ex)
}

const indexIntro = `# API Reference

Every endpoint of the RouteVPN Core REST API, with its authentication,
permission, parameters, an example request and example responses. The pages
are generated from the contract, [api/openapi/openapi.yaml](../openapi.yaml)
(OpenAPI {openapi}), and the router's route tables, so they always list exactly the implemented
endpoints. Change the spec and run ` + "`make api-docs`" + `; never edit these
files by hand.

Background that applies to every endpoint:

- [api-conventions.md](../api-conventions.md): envelope, pagination,
  idempotency, rate limits, versioning.
- [authentication.md](../authentication.md): tokens, refresh, two-factor
  authentication, the dashboard's cookie transport.
- [error-codes.md](../error-codes.md): every error code.
- [endpoint-reference.md](../endpoint-reference.md): hand-written notes on
  behaviour, grouped by phase.

## Running the examples

The examples use two shell variables:

` + "```bash" + `
export API=https://api.routevpn.example   # or http://localhost:8080 for the local stack (make dev-up)
export TOKEN=...                          # an access token, see below
` + "```" + `

Get an access token by signing in ([Authentication](auth.md)): the
response's ` + "`data.access_token`" + ` is valid for 15 minutes, and
` + "`data.refresh_token`" + ` gets a new pair. Staff accounts finish the sign-in
with their second factor. Admin endpoints need a staff account with
two-factor authentication and the permission shown for the endpoint.
Creating requests that support it take an ` + "`Idempotency-Key`" + ` header
(` + "`uuidgen`" + ` makes one). The examples pipe nicely into ` + "`jq`" + `.

## Example values

Example bodies are checked against the schema when the reference is
generated, so every field, type, format and enum value shown is one the API
accepts or returns. The values themselves are illustrative: IDs are
well-formed but made up (the same object keeps the same ID across examples),
times are fixed, and nullable fields are shown as ` + "`null`" + ` when they are
usually empty (for example ` + "`revoked_at`" + ` of a live object). Lists show one
item.
`

func statusText(code string) string {
	t := map[string]string{
		"200": "OK", "201": "Created", "202": "Accepted", "204": "No Content",
		"400": "Bad Request", "401": "Unauthorized", "403": "Forbidden", "404": "Not Found",
		"405": "Method Not Allowed", "409": "Conflict", "413": "Payload Too Large",
		"415": "Unsupported Media Type", "422": "Unprocessable Entity", "429": "Too Many Requests",
		"500": "Internal Server Error", "503": "Service Unavailable",
	}[code]
	return t
}

// cell makes text safe for one Markdown table cell.
func cell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

func sentence(s string) string {
	s = cell(s)
	if s != "" && !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

var nonSlug = regexp.MustCompile(`[^\p{L}\p{N}\- _]`)

// anchor returns GitHub's heading anchor for title, numbered when the same
// title occurs again on the page.
func anchor(title string, used map[string]int) string {
	a := strings.ToLower(strings.TrimSpace(title))
	a = nonSlug.ReplaceAllString(a, "")
	a = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return '-'
		}
		return r
	}, a)
	n := used[a]
	used[a]++
	if n > 0 {
		return fmt.Sprintf("%s-%d", a, n)
	}
	return a
}
