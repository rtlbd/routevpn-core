package httpx

import "strings"

// ETagMatches reports whether the value of an If-None-Match header matches
// the entity tag etag (RFC 9110 section 13.1.2): "*" matches any current
// representation, and tags are compared weakly, so a tag an intermediary
// weakened ("W/" prefix) still matches. A malformed list matches nothing
// from the first malformed member on.
func ETagMatches(header, etag string) bool {
	want := strings.TrimPrefix(etag, "W/")
	if len(want) < 2 || want[0] != '"' || want[len(want)-1] != '"' {
		return false
	}
	h := header
	for {
		h = strings.TrimLeft(h, " \t,")
		switch {
		case h == "":
			return false
		case h[0] == '*':
			return true
		}
		h = strings.TrimPrefix(h, "W/")
		if len(h) < 2 || h[0] != '"' {
			return false
		}
		end := strings.IndexByte(h[1:], '"')
		if end < 0 {
			return false
		}
		if h[:end+2] == want {
			return true
		}
		h = h[end+2:]
	}
}
