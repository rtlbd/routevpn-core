package vouchers

import (
	"strings"
	"testing"
)

func TestCodeFormat(t *testing.T) {
	seen := map[string]bool{}
	for range 500 {
		c, err := newCode()
		if err != nil {
			t.Fatal(err)
		}
		if len(c) != codeLen || seen[c] {
			t.Fatalf("code %q (len %d, repeated %v)", c, len(c), seen[c])
		}
		seen[c] = true
		d := Display(c)
		if len(d) != codeLen+5 || strings.Count(d, "-") != 5 {
			t.Fatalf("display %q", d)
		}
		// Display form, lower case and spacing all normalise back.
		for _, in := range []string{d, strings.ToLower(d), " " + strings.ReplaceAll(d, "-", " ") + " ", c} {
			got, err := normalise(in)
			if err != nil || got != c {
				t.Fatalf("normalise(%q) = %q, %v; want %q", in, got, err, c)
			}
		}
		if len(hash(c)) != 32 || len(hint(c)) != 4 {
			t.Fatal("hash or hint")
		}
	}
}

func TestCodeRejectsTyposAndJunk(t *testing.T) {
	c, _ := newCode()
	// Any single-symbol substitution is caught by the mod-37 check symbol.
	for i := 0; i < dataLen; i++ {
		for _, r := range alphabet {
			if byte(r) == c[i] {
				continue
			}
			typo := c[:i] + string(r) + c[i+1:]
			if _, err := normalise(typo); err == nil {
				t.Fatalf("typo at %d accepted: %q", i, typo)
			}
		}
	}
	// Adjacent transpositions too.
	for i := 0; i < dataLen-1; i++ {
		if c[i] == c[i+1] {
			continue
		}
		sw := c[:i] + string(c[i+1]) + string(c[i]) + c[i+2:]
		if _, err := normalise(sw); err == nil {
			t.Fatalf("transposition at %d accepted", i)
		}
	}
	for _, in := range []string{"", "ABC", c + "0", c[:dataLen], strings.Repeat("Z", codeLen), "ÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜÜ",
		strings.Repeat("A", 100), c[:dataLen] + "#"} {
		if _, err := normalise(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	// Ambiguous letters read as digits: O -> 0, I/L -> 1.
	if got, err := normalise(strings.NewReplacer("0", "O", "1", "I").Replace(c)); err != nil || got != c {
		t.Fatalf("ambiguous letters: %v", err)
	}
}
