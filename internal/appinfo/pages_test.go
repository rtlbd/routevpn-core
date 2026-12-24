package appinfo

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rtlbd/routevpn-core/internal/users"
)

func section(title, text string) Section {
	return Section{Title: Text{EN: &title}, Text: Text{EN: &text}}
}

// TestNormalizePage: the limits are those the Android app applies
// (PageParser); a value the Core accepts must pass there.
func TestNormalizePage(t *testing.T) {
	long := func(n int) string { return strings.Repeat("ক", n) }
	fields := func(err error) []string {
		var ve *users.ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("not a validation error: %v", err)
		}
		var out []string
		for _, f := range ve.Fields {
			out = append(out, f.Field)
		}
		return out
	}
	ok := section("Devices", "As many as your plan includes.")
	many := func(n int) []Section { return slices.Repeat([]Section{ok}, n) }
	for what, tc := range map[string]struct {
		in   []Section
		want []string
	}{
		"no title":               {[]Section{ok, {Text: ok.Text}}, []string{"sections.1.title"}},
		"no text":                {[]Section{{Title: ok.Title}}, []string{"sections.0.text"}},
		"blank title and text":   {[]Section{section("  ", " \n ")}, []string{"sections.0.title", "sections.0.text"}},
		"title on two lines":     {[]Section{section("a\nb", "x")}, []string{"sections.0.title.en"}},
		"title of 121":           {[]Section{section(long(121), "x")}, []string{"sections.0.title.en"}},
		"text of 4001":           {[]Section{section("a", long(4001))}, []string{"sections.0.text.en"}},
		"tab in the text":        {[]Section{section("a", "x\ty")}, []string{"sections.0.text.en"}},
		"bidi override":          {[]Section{section("a", "x\u202ey")}, []string{"sections.0.text.en"}},
		"line separator":         {[]Section{section("a", "x\u2028y")}, []string{"sections.0.text.en"}},
		"51 sections":            {many(51), []string{"sections"}},
		"more than 256 KiB":      {slices.Repeat([]Section{section("a", long(4000))}, 22), []string{"sections"}},
		"every problem at once":  {[]Section{{Title: ok.Title}, section("a\nb", "x")}, []string{"sections.0.text", "sections.1.title.en"}},
		"invalid UTF-8 in title": {[]Section{section("a\xffb", "x")}, []string{"sections.0.title.en"}},
	} {
		if _, err := NormalizePage(tc.in); err == nil {
			t.Errorf("%s: accepted", what)
		} else if got := fields(err); !slices.Equal(got, tc.want) {
			t.Errorf("%s: fields %v, want %v", what, got, tc.want)
		}
	}

	bn, blank := " র\u200d্যাব ", " "
	got, err := NormalizePage([]Section{
		{Title: Text{EN: &blank, BN: &bn}, Text: Text{EN: ptr("- one\r\n- two\r\rthree \n")}},
		section(long(120), long(4000)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if s := got[0]; s.Title.EN != nil || *s.Title.BN != "র\u200d্যাব" || *s.Text.EN != "- one\n- two\n\nthree" || s.Text.BN != nil {
		t.Fatalf("canonical form: %+v", s)
	}
	for _, in := range [][]Section{nil, {}, many(50)} {
		if out, err := NormalizePage(in); err != nil || out == nil || len(out) != len(in) {
			t.Fatalf("%d sections: %v %v", len(in), out, err)
		}
	}
}
