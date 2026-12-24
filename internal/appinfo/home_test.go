package appinfo

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/users"
)

func fullHome() Home {
	end := time.Date(2027, 3, 20, 18, 0, 0, 0, time.UTC)
	return Home{Banner: &Banner{Style: StyleNews, Icon: ptr(IconFlag), Country: ptr("JP"),
		Title: Text{EN: ptr("Japan is live"), BN: ptr("জাপান চালু")}, Text: Text{EN: ptr("New server location")},
		URL: ptr("https://routevpn.example/japan"), EndsAt: &end}}
}

// fieldReasons returns every "field: reason" of a validation error.
func fieldReasons(t *testing.T, err error) []string {
	t.Helper()
	var ve *users.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("not a validation error: %v", err)
	}
	var out []string
	for _, f := range ve.Fields {
		out = append(out, f.Field+": "+f.Reason)
	}
	return out
}

// TestNormalizeHome: the main screen's banner is held to the rules of the
// login screen's (TestNormalizeLogin has every rule), under its own names.
func TestNormalizeHome(t *testing.T) {
	if got, err := NormalizeHome(Home{}); err != nil || got.Banner != nil {
		t.Fatalf("empty: %+v %v", got, err)
	}
	in := fullHome()
	in.Banner.Country, in.Banner.Title.EN = ptr("jp"), ptr("  Japan is live ")
	if got, err := NormalizeHome(in); err != nil || len(got.changed(fullHome())) != 0 {
		t.Fatalf("full: %+v %v", got.Banner, err)
	}

	for name, b := range map[string]Banner{
		"every value bad": {Style: "red", Icon: ptr("star"), Country: ptr("J1"), URL: ptr("http://a.example"),
			Title: Text{EN: ptr(strings.Repeat("a", 31)), BN: ptr("a\nb")}, Text: Text{EN: ptr(strings.Repeat("a", 61)), BN: ptr("a\u202eb")}},
		"no title":             {Style: StyleNews},
		"flag without country": {Style: StyleNews, Icon: ptr(IconFlag), Title: Text{EN: ptr("x")}},
		"country without flag": {Style: StyleNews, Country: ptr("JP"), Title: Text{EN: ptr("x")}},
	} {
		_, err := NormalizeHome(Home{Banner: &b})
		got := fieldReasons(t, err)
		_, err = NormalizeLogin(Login{Banner: &b})
		want := fieldReasons(t, err)
		for i := range want {
			want[i] = strings.Replace(want[i], "login.", "home.", 1)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}

	// Normalize reports the home fields after the login ones.
	bad := &Banner{Style: "red", Title: Text{EN: ptr("x")}}
	_, err := Normalize(Content{Links: Links{Renew: ptr("x")}, Login: Login{Banner: bad}, Home: Home{Banner: bad}})
	if got := fieldReasons(t, err); len(got) != 3 || !strings.HasPrefix(got[0], "links.renew: ") ||
		!strings.HasPrefix(got[1], "login.banner.style: ") || !strings.HasPrefix(got[2], "home.banner.style: ") {
		t.Fatalf("Normalize: %q", got)
	}
}

func TestHomeAt(t *testing.T) {
	h := fullHome()
	end := *h.Banner.EndsAt
	if h.At(end.Add(-time.Second)).Banner == nil {
		t.Fatal("dropped before its end")
	}
	if h.At(end).Banner != nil || h.Banner == nil {
		t.Fatal("not dropped at its end, or At changed its receiver")
	}
	h.Banner.EndsAt = nil
	if h.At(end).Banner == nil {
		t.Fatal("dropped without an end")
	}
	if (Home{}).At(end).Banner != nil {
		t.Fatal("a banner from nowhere")
	}
}

// TestHomeChanged: the two banners are told apart.
func TestHomeChanged(t *testing.T) {
	banner := fullHome().Banner
	other := *banner
	other.Text.BN = ptr("নতুন সার্ভার")
	for name, c := range map[string]struct {
		a, b Content
		want []string
	}{
		"nothing":     {Content{Home: fullHome()}, Content{Home: fullHome()}, nil},
		"text":        {Content{Home: fullHome()}, Content{Home: Home{Banner: &other}}, []string{"home.banner"}},
		"removed":     {Content{Home: fullHome()}, Content{}, []string{"home.banner"}},
		"moved":       {Content{Login: Login{Banner: banner}}, Content{Home: Home{Banner: banner}}, []string{"login.banner", "home.banner"}},
		"login's own": {Content{Login: Login{Banner: banner}, Home: fullHome()}, Content{Home: fullHome()}, []string{"login.banner"}},
	} {
		if got := changedFields(c.a, c.b); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
