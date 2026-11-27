package httpx

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	type pos struct {
		T  time.Time `json:"t"`
		ID string    `json:"id"`
	}
	in := pos{T: time.Date(2026, 11, 27, 1, 2, 3, 4000, time.UTC), ID: "abc"}
	s, err := EncodeCursor(in)
	if err != nil {
		t.Fatal(err)
	}
	var out pos
	if e := DecodeCursor(s, &out); e != nil || !out.T.Equal(in.T) || out.ID != "abc" {
		t.Fatalf("round trip: %+v %v", out, e)
	}
	for _, bad := range []string{"!!!", "bm90IGpzb24", strings.Repeat("a", MaxCursorLength+1)} {
		if e := DecodeCursor(bad, &out); e == nil || e.Code != CodeValidationFailed {
			t.Errorf("cursor %q should be rejected", bad)
		}
	}
}

func TestParseLimit(t *testing.T) {
	for q, want := range map[string]int{"": 20, "?limit=1": 1, "?limit=100": 100} {
		n, e := ParseLimit(httptest.NewRequest("GET", "/x"+q, nil), 20, 100)
		if e != nil || n != want {
			t.Errorf("%q: %d %v", q, n, e)
		}
	}
	for _, q := range []string{"?limit=0", "?limit=101", "?limit=abc", "?limit=-1"} {
		if _, e := ParseLimit(httptest.NewRequest("GET", "/x"+q, nil), 20, 100); e == nil {
			t.Errorf("%q should be rejected", q)
		}
	}
}
