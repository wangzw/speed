package model

import (
	"strings"
	"unicode"
)

// TenantShaped reports whether s has the shape of a tenant identifier:
// non-empty, with no white space and no control character.
func TenantShaped(s string) bool {
	if s == "" {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}
