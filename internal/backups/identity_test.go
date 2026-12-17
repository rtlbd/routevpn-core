package backups

import (
	"strings"
	"testing"
)

func TestIdentityFormat(t *testing.T) {
	for id, want := range map[string]bool{
		"AGE-SECRET-KEY-1" + strings.Repeat("Q", 58):    true,
		"AGE-SECRET-KEY-PQ-1" + strings.Repeat("Q", 58): true, // age 1.4 and later, by default
		"AGE-SECRET-KEY-1" + strings.Repeat("Q", 57):    false,
		"AGE-SECRET-KEY-PQ-1" + strings.Repeat("q", 58): false,
		"age1" + strings.Repeat("q", 58):                false,
	} {
		if identityRe.MatchString(id) != want {
			t.Errorf("%.24s…: %v, want %v", id, !want, want)
		}
	}
}
