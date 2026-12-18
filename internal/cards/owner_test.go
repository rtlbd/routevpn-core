package cards_test

import (
	"testing"
	"unicode/utf8"

	"github.com/rtlbd/routevpn-core/internal/cards"
)

func TestMaskEmail(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"rahim@gmail.com", "ra•••@gmail.com"},
		{"abcd@example.com", "ab•••@example.com"},
		{"abc@example.com", "a•••@example.com"},
		{"ab@example.com", "a•••@example.com"},
		{"a@example.com", "a•••@example.com"},
		{"@example.com", "•••@example.com"},
		// By runes: a non-ASCII local part is never cut inside a character.
		{"রহিমা@example.com", "রহ•••@example.com"},
		{"রহি@example.com", "র•••@example.com"},
		{"ñandú@correo.es", "ña•••@correo.es"},
		// The domain is kept unchanged, also an internationalised one.
		{"karim@ডাক.বাংলা", "ka•••@ডাক.বাংলা"},
		// The last "@" separates the domain (a quoted local part may hold one).
		{`"a@b"@example.com`, `"a•••@example.com`},
		// Not an address: nothing of it is shown.
		{"no-at-sign", "•••"},
		{"", "•••"},
	} {
		got := cards.MaskEmail(tc.in)
		if got != tc.want {
			t.Errorf("MaskEmail(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("MaskEmail(%q) = %q is not valid UTF-8", tc.in, got)
		}
	}
}
