package mount

import (
	"net/url"
	"strings"
)

// LandingFragment and LandingEmailKey are the fragment keys of a failure landing.
const (
	LandingFragment = "authn_error"
	LandingEmailKey = "authn_email"
)

// FailureLanding returns landing with its fragment removed and
// "#authn_error=<code>" appended, plus "&authn_email=<email>" when email is
// non-empty, both query-escaped.
func FailureLanding(landing, code, email string) string {
	if i := strings.IndexByte(landing, '#'); i >= 0 {
		landing = landing[:i]
	}
	target := landing + "#" + LandingFragment + "=" + url.QueryEscape(code)
	if email != "" {
		target += "&" + LandingEmailKey + "=" + url.QueryEscape(email)
	}
	return target
}
