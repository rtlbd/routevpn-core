// Package apidoc renders the API reference in docs/api/reference from the
// OpenAPI document (api/openapi/openapi.yaml) and the router's own tables:
// one page per area, and for every operation its authentication, permission,
// parameters, a curl request and example responses.
//
// Examples come from the spec's `example` or `examples` where it has them,
// and are otherwise derived from the schema (formats, enums, defaults,
// limits and a few field-name conventions). Every example is then checked
// against its schema, so the reference cannot show a body the API would
// refuse or never send. The pages are generated, never edited by hand: run
// `make api-docs`. TestAPIReferenceIsInSync (internal/app/api) fails when
// they drift from the spec or the route tables.
package apidoc

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// spec wraps the parsed OpenAPI document and collects problems found while
// rendering it.
type spec struct {
	root     *yaml.Node
	problems []string
}

func parseSpec(b []byte) (*spec, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(b, &n); err != nil {
		return nil, fmt.Errorf("apidoc: parse openapi: %w", err)
	}
	if n.Kind != yaml.DocumentNode || len(n.Content) != 1 || n.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("apidoc: openapi document is not a mapping")
	}
	return &spec{root: n.Content[0]}, nil
}

func (s *spec) problem(format string, args ...any) {
	s.problems = append(s.problems, fmt.Sprintf(format, args...))
}

// get returns the value of key in a mapping node, or nil.
func get(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// str returns the scalar value of key in n, or "".
func str(n *yaml.Node, key string) string {
	if v := get(n, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

// pairs returns the key/value pairs of a mapping node in document order.
func pairs(n *yaml.Node) [][2]*yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	out := make([][2]*yaml.Node, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		out = append(out, [2]*yaml.Node{n.Content[i], n.Content[i+1]})
	}
	return out
}

// lookup resolves a local JSON pointer such as "#/components/schemas/Node".
func (s *spec) lookup(ref string) *yaml.Node {
	if !strings.HasPrefix(ref, "#/") {
		s.problem("unsupported $ref %q", ref)
		return nil
	}
	n := s.root
	for _, part := range strings.Split(ref[2:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		if n = get(n, part); n == nil {
			s.problem("unresolved $ref %q", ref)
			return nil
		}
	}
	return n
}

// deref follows $ref chains. name is the last component name passed through
// (for example "Node" for #/components/schemas/Node), or "" when n had no
// $ref.
func (s *spec) deref(n *yaml.Node) (out *yaml.Node, name string) {
	for i := 0; n != nil && i < 32; i++ {
		ref := str(n, "$ref")
		if ref == "" {
			return n, name
		}
		name = ref[strings.LastIndex(ref, "/")+1:]
		n = s.lookup(ref)
	}
	return n, name
}

// value converts a YAML node to a JSON value, keeping mapping order.
func value(n *yaml.Node) any {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 1 {
			return value(n.Content[0])
		}
		return nil
	case yaml.AliasNode:
		return value(n.Alias)
	case yaml.MappingNode:
		o := &object{}
		for _, p := range pairs(n) {
			o.set(p[0].Value, value(p[1]))
		}
		return o
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			out = append(out, value(c))
		}
		return out
	default:
		var v any
		if err := n.Decode(&v); err != nil {
			return n.Value
		}
		switch x := v.(type) {
		case int:
			return int64(x)
		case uint64:
			return int64(x) //nolint:gosec // example integers in the spec are small
		default:
			return v
		}
	}
}
