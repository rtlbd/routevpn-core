package httpx

import "testing"

func TestETagMatches(t *testing.T) {
	const tag = `"abc"`
	cases := []struct {
		header, etag string
		want         bool
	}{
		{``, tag, false},
		{`"abc"`, tag, true},
		{`W/"abc"`, tag, true},
		{`"abc"`, `W/"abc"`, true},
		{`"xyz"`, tag, false},
		{`"xyz", "abc"`, tag, true},
		{`"xyz",W/"abc"`, tag, true},
		{` , "abc" `, tag, true},
		{`*`, tag, true},
		{`abc`, tag, false},
		{`"abc`, tag, false},
		{`"ab"c"`, tag, false},
		{`"x,y", "abc"`, tag, true},
		{`"abcd"`, tag, false},
		{`"abc"`, ``, false},
		{`"abc"`, `abc`, false},
	}
	for _, c := range cases {
		if got := ETagMatches(c.header, c.etag); got != c.want {
			t.Errorf("ETagMatches(%q, %q) = %v, want %v", c.header, c.etag, got, c.want)
		}
	}
}
