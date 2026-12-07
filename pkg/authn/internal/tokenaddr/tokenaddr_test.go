package tokenaddr_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/internal/tokenaddr"
	"github.com/vislake/speed/pkg/authn/token"
)

// resolve loads body through the modules that declare the items Resolve reads.
func resolve(t *testing.T, body string) (tokenaddr.Addresses, error) {
	t.Helper()
	reader := authntest.ConfigReaderAll(t, body, gate.Module(), token.Module())
	return tokenaddr.Resolve(reader)
}

// TestTheIssuerAndAudienceDefaultToThePublicAddress defaults both to the public address.
func TestTheIssuerAndAudienceDefaultToThePublicAddress(t *testing.T) {
	const public = "https://auth.example.com"
	a, err := resolve(t, `{"authn":{"gate":{"mount":{"public-url":"`+public+`"}}}}`)
	if err != nil {
		t.Fatalf("resolving: %v", err)
	}
	if a.PublicURL != public {
		t.Errorf("the public address is %q, want %q", a.PublicURL, public)
	}
	if a.Issuer != public {
		t.Errorf("the issuer is %q, want the public address %q", a.Issuer, public)
	}
	if !slices.Equal(a.Audience, []string{public}) {
		t.Errorf("the audience is %v, want [%s]", a.Audience, public)
	}
}

// TestAnEmptyAudienceDefaultsToTheIssuerNotThePublicAddress pins that an empty
// audience takes the issuer, even when a public address differs from it or is
// absent altogether.
func TestAnEmptyAudienceDefaultsToTheIssuerNotThePublicAddress(t *testing.T) {
	const issuer = "https://issuer.example.com"
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "a public address distinct from the issuer",
			body: `{"authn":{"token":{"issuer":"` + issuer + `"},"gate":{"mount":{"public-url":"https://public.example.com"}}}}`,
		},
		{
			name: "no public address",
			body: `{"authn":{"token":{"issuer":"` + issuer + `"}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := resolve(t, tc.body)
			if err != nil {
				t.Fatalf("resolving: %v", err)
			}
			if want := []string{issuer}; !slices.Equal(a.Audience, want) {
				t.Errorf("the audience is %v, want [%s]", a.Audience, want)
			}
		})
	}
}

// TestAConfiguredAudienceAndIssuerWin keeps a configured audience and issuer.
func TestAConfiguredAudienceAndIssuerWin(t *testing.T) {
	a, err := resolve(t, `{"authn":{
		"token":{"issuer":"https://issuer.example.com","audience":["https://one.example.com","https://two.example.com"]},
		"gate":{"mount":{"public-url":"https://public.example.com"}}}}`)
	if err != nil {
		t.Fatalf("resolving: %v", err)
	}
	if a.Issuer != "https://issuer.example.com" {
		t.Errorf("the issuer is %q, want the configured one", a.Issuer)
	}
	want := []string{"https://one.example.com", "https://two.example.com"}
	if !slices.Equal(a.Audience, want) {
		t.Errorf("the audience is %v, want %v", a.Audience, want)
	}
	if a.PublicURL != "https://public.example.com" {
		t.Errorf("the public address is %q, want the configured one", a.PublicURL)
	}
}

// TestBlankAudienceEntriesAndPublicURLSpacesAreDropped drops blank audience entries and trims the public address.
func TestBlankAudienceEntriesAndPublicURLSpacesAreDropped(t *testing.T) {
	a, err := resolve(t, `{"authn":{
		"token":{"issuer":"https://iss.example.com","audience":["","  ","https://api.example.com"]},
		"gate":{"mount":{"public-url":"  https://public.example.com  "}}}}`)
	if err != nil {
		t.Fatalf("resolving: %v", err)
	}
	if !slices.Equal(a.Audience, []string{"https://api.example.com"}) {
		t.Errorf("the audience is %v, want the one non-blank entry", a.Audience)
	}
	if a.PublicURL != "https://public.example.com" {
		t.Errorf("the public address is %q, want it trimmed", a.PublicURL)
	}
}

// TestAnEmptyAudienceNamesTheItemThatWouldDefaultIt pins the refusal of an audience with nothing to default it to.
func TestAnEmptyAudienceNamesTheItemThatWouldDefaultIt(t *testing.T) {
	_, err := resolve(t, `{}`)
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("an audience with nothing to default to gave %v, want ErrInvalidConfig", err)
	}
	const want = "authn: the configuration holds a value it cannot run on: authn.token.audience is empty, " +
		"and no authn.gate.mount.public-url is configured to default it to"
	if err.Error() != want {
		t.Errorf("the refusal reads %q, want %q", err, want)
	}
}

// TestAnEmptyIssuerNamesTheIssuerItem pins the refusal of an empty issuer when an audience is configured.
func TestAnEmptyIssuerNamesTheIssuerItem(t *testing.T) {
	_, err := resolve(t, `{"authn":{"token":{"audience":["https://api.example.com"]}}}`)
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("an empty issuer gave %v, want ErrInvalidConfig", err)
	}
	const want = "authn: the configuration holds a value it cannot run on: authn.token.issuer is empty, " +
		"and an access token carries it as its issuer"
	if err.Error() != want {
		t.Errorf("the refusal reads %q, want %q", err, want)
	}
}

// TestWithin holds the audience-address rule over the shapes an address takes.
func TestWithin(t *testing.T) {
	a := tokenaddr.Addresses{
		PublicURL: "https://auth.example.com",
		Issuer:    "https://auth.example.com",
		Audience: []string{
			"https://api.example.com",
			"https://auth.example.com/tenant",
			"https://api.example.com:8443",
		},
	}
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"an audience URL itself", "https://api.example.com", true},
		{"a path under it", "https://api.example.com/v1/tools", true},
		{"the default port written out", "https://api.example.com:443/v1", true},
		{"a configured path itself", "https://auth.example.com/tenant", true},
		{"a path under a configured path", "https://auth.example.com/tenant/info", true},
		{"a sibling path sharing a prefix", "https://auth.example.com/tenantx", false},
		{"a sibling path sharing a prefix with a segment", "https://auth.example.com/tenant-two", false},
		{"another scheme", "http://api.example.com", false},
		{"another scheme on the same port", "http://api.example.com:8443/x", false},
		{"another host", "https://other.example.com", false},
		{"another port", "https://api.example.com:9000", false},
		{"the matching non-default port", "https://api.example.com:8443/x", true},
		{"a dot segment", "https://api.example.com/./v1", false},
		{"a parent segment", "https://api.example.com/v1/../x", false},
		{"a percent-encoded dot segment", "https://api.example.com/%2e/v1", false},
		{"a percent-encoded parent segment", "https://api.example.com/%2e%2e/x", false},
		{"a userinfo before the host", "https://user:pass@api.example.com/v1", false},
		{"a user-only userinfo", "https://user@api.example.com/v1", false},
		{"a query", "https://api.example.com/v1?x=1", false},
		{"a fragment", "https://api.example.com/v1#frag", false},
		{"a bare query marker", "https://api.example.com?", false},
		{"not a URL", "api.example.com", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := a.Within(tc.raw); got != tc.want {
				t.Errorf("Within(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

// TestWithinComparesTheAddressAsWritten holds that Within normalises nothing: a
// trailing slash makes two addresses different, and a dot segment is refused
// rather than resolved.
func TestWithinComparesTheAddressAsWritten(t *testing.T) {
	withSlash := tokenaddr.Addresses{Audience: []string{"https://h/"}}
	if !withSlash.Within("https://h/") {
		t.Error("the audience URL itself is refused")
	}
	if withSlash.Within("https://h") {
		t.Error("https://h is accepted against the audience URL https://h/, want the trailing slash to matter")
	}
	withoutSlash := tokenaddr.Addresses{Audience: []string{"https://h"}}
	if !withoutSlash.Within("https://h") {
		t.Error("the audience URL itself is refused")
	}
	if !withoutSlash.Within("https://h/x") {
		t.Error("a path under the audience URL is refused")
	}
	tenant := tokenaddr.Addresses{Audience: []string{"https://h/tenant"}}
	if tenant.Within("https://h/tenant/../x") {
		t.Error("a dot segment is accepted, want it refused")
	}
}

// TestTheIssuerIsTrimmed pins that the spaces around a configured issuer are removed.
func TestTheIssuerIsTrimmed(t *testing.T) {
	a, err := resolve(t, `{"authn":{"token":{"issuer":"  https://issuer.example.com  ","audience":["https://api.example.com"]}}}`)
	if err != nil {
		t.Fatalf("resolving: %v", err)
	}
	if a.Issuer != "https://issuer.example.com" {
		t.Errorf("the issuer is %q, want it trimmed", a.Issuer)
	}
}

// TestWithinWithoutAnAudienceRefusesEverything holds that an empty Addresses contains no address.
func TestWithinWithoutAnAudienceRefusesEverything(t *testing.T) {
	var a tokenaddr.Addresses
	for _, raw := range []string{"", "https://api.example.com", "/path"} {
		if a.Within(raw) {
			t.Errorf("an empty audience accepts %q", raw)
		}
	}
}

// TestWithinSkipsAnAudienceEntryThatIsNotAURL holds that a malformed audience entry matches nothing.
func TestWithinSkipsAnAudienceEntryThatIsNotAURL(t *testing.T) {
	a := tokenaddr.Addresses{Audience: []string{"not a url", "https://api.example.com"}}
	if !a.Within("https://api.example.com/x") {
		t.Error("the well-formed entry does not match")
	}
	if a.Within("not a url") || a.Within("/path") {
		t.Error("the malformed entry matched")
	}
}
