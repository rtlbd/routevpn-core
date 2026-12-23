package appinfo

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/users"
)

func fullLogin() Login {
	end := time.Date(2027, 3, 20, 18, 0, 0, 0, time.UTC)
	return Login{
		Notice: &Notice{Text: Text{EN: ptr("Maintenance tonight, 2–3 AM"), BN: ptr("আজ রাত ২টা–৩টা মেইনটেন্যান্স")}, EndsAt: &end},
		Banner: &Banner{Style: StyleOffer, Icon: ptr(IconMoon), Title: Text{EN: ptr("Eid offer"), BN: ptr("ঈদ অফার")},
			Text: Text{EN: ptr("20% off all plans")}, URL: ptr("https://routevpn.example/eid"), EndsAt: &end},
	}
}

func TestNormalizeLogin(t *testing.T) {
	// Nothing set is valid.
	if got, err := NormalizeLogin(Login{}); err != nil || got.Notice != nil || got.Banner != nil {
		t.Fatalf("empty: %+v %v", got, err)
	}
	if got, err := NormalizeLogin(fullLogin()); err != nil || len(got.changed(fullLogin())) != 0 {
		t.Fatalf("full: %+v %v", got, err)
	}

	// Trimmed, empty as not set, country upper-cased, ends kept to the second in UTC.
	local := time.Date(2027, 3, 21, 0, 0, 0, 999, time.FixedZone("BD", 6*3600))
	got, err := NormalizeLogin(Login{
		Notice: &Notice{Text: Text{EN: ptr("  Outage  "), BN: ptr(" ")}, URL: ptr("")},
		Banner: &Banner{Style: StyleNews, Icon: ptr(IconFlag), Country: ptr("jp"), Title: Text{BN: ptr("জাপান চালু")}, EndsAt: &local},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := got.Notice; *n.Text.EN != "Outage" || n.Text.BN != nil || n.URL != nil || n.EndsAt != nil {
		t.Fatalf("notice: %+v", n)
	}
	if b := got.Banner; *b.Country != "JP" || !b.EndsAt.Equal(time.Date(2027, 3, 20, 18, 0, 0, 0, time.UTC)) || !b.Text.empty() {
		t.Fatalf("banner: %+v", b)
	}

	edit := func(f func(n *Notice, b *Banner)) Login {
		l := fullLogin()
		f(l.Notice, l.Banner)
		return l
	}
	for name, c := range map[string]struct {
		in   Login
		want []string
	}{
		"notice without text":     {edit(func(n *Notice, _ *Banner) { n.Text = Text{EN: ptr(" ")} }), []string{"login.notice.text"}},
		"notice of 61 characters": {edit(func(n *Notice, _ *Banner) { n.Text.BN = ptr(strings.Repeat("ক", 61)) }), []string{"login.notice.text.bn"}},
		"notice on two lines":     {edit(func(n *Notice, _ *Banner) { n.Text.EN = ptr("a\nb") }), []string{"login.notice.text.en"}},
		"notice bidi override":    {edit(func(n *Notice, _ *Banner) { n.Text.EN = ptr("a\u202eb") }), []string{"login.notice.text.en"}},
		"http link":               {edit(func(n *Notice, b *Banner) { n.URL, b.URL = ptr("http://a.example"), ptr("javascript:x") }), []string{"login.notice.url", "login.banner.url"}},
		"unknown style":           {edit(func(_ *Notice, b *Banner) { b.Style = "red" }), []string{"login.banner.style"}},
		"no style":                {edit(func(_ *Notice, b *Banner) { b.Style = "" }), []string{"login.banner.style"}},
		"unknown icon":            {edit(func(_ *Notice, b *Banner) { b.Icon = ptr("star") }), []string{"login.banner.icon"}},
		"flag without country":    {edit(func(_ *Notice, b *Banner) { b.Icon = ptr(IconFlag) }), []string{"login.banner.country_code"}},
		"country without flag":    {edit(func(_ *Notice, b *Banner) { b.Country = ptr("JP") }), []string{"login.banner.country_code"}},
		"bad country":             {edit(func(_ *Notice, b *Banner) { b.Icon, b.Country = ptr(IconFlag), ptr("J1") }), []string{"login.banner.country_code"}},
		"banner without title":    {edit(func(_ *Notice, b *Banner) { b.Title = Text{} }), []string{"login.banner.title"}},
		"title of 31 characters":  {edit(func(_ *Notice, b *Banner) { b.Title.EN = ptr(strings.Repeat("a", 31)) }), []string{"login.banner.title.en"}},
		"text of 61 characters":   {edit(func(_ *Notice, b *Banner) { b.Text.EN = ptr(strings.Repeat("a", 61)) }), []string{"login.banner.text.en"}},
	} {
		_, err := NormalizeLogin(c.in)
		var ve *users.ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var fields []string
		for _, f := range ve.Fields {
			fields = append(fields, f.Field)
		}
		if !slices.Equal(fields, c.want) {
			t.Errorf("%s: fields %v, want %v", name, fields, c.want)
		}
	}

	// The limits themselves are fine.
	if _, err := NormalizeLogin(edit(func(n *Notice, b *Banner) {
		n.Text.BN, b.Title.EN, b.Text.EN = ptr(strings.Repeat("ক", 60)), ptr(strings.Repeat("a", 30)), ptr(strings.Repeat("😀", 60))
	})); err != nil {
		t.Fatalf("at the limits: %v", err)
	}
	// Normalize reports the login fields with the others.
	c := Content{Links: Links{Renew: ptr("x")}, Login: edit(func(_ *Notice, b *Banner) { b.Style = "red" })}
	var ve *users.ValidationError
	if _, err := Normalize(c); !errors.As(err, &ve) || len(ve.Fields) != 2 || ve.Fields[1].Field != "login.banner.style" {
		t.Fatalf("Normalize: %v", err)
	}
}

func TestLoginAt(t *testing.T) {
	l := fullLogin()
	end := *l.Notice.EndsAt
	l.Banner.EndsAt = nil
	if got := l.At(end.Add(-time.Second)); got.Notice == nil || got.Banner == nil {
		t.Fatalf("before the end: %+v", got)
	}
	// Ended exactly at ends_at; without an end it stays.
	if got := l.At(end); got.Notice != nil || got.Banner == nil {
		t.Fatalf("at the end: %+v", got)
	}
	if l.Notice == nil {
		t.Fatal("At changed its receiver")
	}
}

func TestLoginChanged(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(l *Login)
		want []string
	}{
		"nothing":        {func(*Login) {}, nil},
		"notice text":    {func(l *Login) { l.Notice.Text.BN = nil }, []string{"login.notice"}},
		"notice end":     {func(l *Login) { l.Notice.EndsAt = nil }, []string{"login.notice"}},
		"notice removed": {func(l *Login) { l.Notice = nil }, []string{"login.notice"}},
		"banner icon":    {func(l *Login) { l.Banner.Icon = nil }, []string{"login.banner"}},
		"both":           {func(l *Login) { l.Notice.URL, l.Banner = ptr("https://a.example"), nil }, []string{"login.notice", "login.banner"}},
	} {
		b := fullLogin()
		c.edit(&b)
		if got := fullLogin().changed(b); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
