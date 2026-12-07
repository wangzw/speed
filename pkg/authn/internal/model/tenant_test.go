package model

import "testing"

func withRune(r rune) string { return "tenant" + string(r) + "a" }

// TestTenantShaped holds the tenant identifier shape: non-empty, with no white
// space and no control character.
func TestTenantShaped(t *testing.T) {
	for _, c := range []struct {
		name string
		in   string
		want bool
	}{
		{"the empty string", "", false},
		{"a space", "tenant a", false},
		{"a tab", withRune(0x09), false},
		{"a line feed", withRune(0x0A), false},
		{"a NUL", withRune(0), false},
		{"a non-breaking space", withRune(0x00A0), false},
		{"a control character above ASCII", withRune(0x0080), false},
		{"one byte", "t", true},
		{"a valid identifier", "tenant-a.eu", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := TenantShaped(c.in); got != c.want {
				t.Errorf("TenantShaped(%q) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}
