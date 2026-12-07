package mount

import (
	"strings"
	"testing"
)

// TestCheckReturnToAcceptsARelativePathOrATrustedAbsoluteURL holds that an absolute return target is accepted only for a trusted origin.
func TestCheckReturnToAcceptsARelativePathOrATrustedAbsoluteURL(t *testing.T) {
	trusted := []string{"https://app.example.org"}
	for _, ok := range []string{"/", "/orders", "/orders/42?x=1", "https://app.example.org/after"} {
		if err := CheckReturnTo(ok, trusted); err != nil {
			t.Errorf("CheckReturnTo(%q) = %v, want nil", ok, err)
		}
	}
	bad := []string{
		"", "//evil.example.org", "/a\\b", "/a@b", "/a\nb", "https://evil.example.org/x",
		"http://app.example.org/x", "javascript:alert(1)", "/" + strings.Repeat("a", MaxReturnToBytes),
	}
	for _, v := range bad {
		if err := CheckReturnTo(v, trusted); err == nil {
			t.Errorf("CheckReturnTo(%q) = nil, want a refusal", v)
		}
	}
}
