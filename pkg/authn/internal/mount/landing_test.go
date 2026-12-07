package mount

import "testing"

// TestFailureLandingStripsTheFragmentAndAppendsTheCode holds that a landing keeps its query but replaces any fragment with the query-escaped problem code.
func TestFailureLandingStripsTheFragmentAndAppendsTheCode(t *testing.T) {
	for _, c := range []struct{ landing, code, want string }{
		{"/", "login-failed", "/#authn_error=login-failed"},
		{"/page#stale", "login-failed", "/page#authn_error=login-failed"},
		{"/page?x=1#stale", "login-failed", "/page?x=1#authn_error=login-failed"},
		{"https://app.example.org/after#stale", "a b&c", "https://app.example.org/after#authn_error=a+b%26c"},
	} {
		if got := FailureLanding(c.landing, c.code, ""); got != c.want {
			t.Errorf("FailureLanding(%q, %q, %q) = %q, want %q", c.landing, c.code, "", got, c.want)
		}
	}
}

// TestFailureLandingCarriesTheEmailOnlyWhenOneIsGiven holds that authn_email appears only for a non-empty address and is query-escaped.
func TestFailureLandingCarriesTheEmailOnlyWhenOneIsGiven(t *testing.T) {
	if got, want := FailureLanding("/", "link-required", "a***@home.org"),
		"/#authn_error=link-required&authn_email=a%2A%2A%2A%40home.org"; got != want {
		t.Errorf("FailureLanding with an email = %q, want %q", got, want)
	}
	if got, want := FailureLanding("/", "link-required", ""), "/#authn_error=link-required"; got != want {
		t.Errorf("FailureLanding without an email = %q, want %q", got, want)
	}
}
