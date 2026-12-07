// Package tokenaddr holds the issuer and audience access tokens carry, after
// the defaulting of authn.token.issuer, authn.token.audience and
// authn.gate.mount.public-url, and the rule that decides whether an address
// lies within that audience.
package tokenaddr

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/config"
)

const (
	moduleKeyPrefix   = "authn.token"
	issuerItem        = "issuer"
	audienceItem      = "audience"
	gateNamespace     = "authn.gate"
	gatePublicURLItem = "mount.public-url"
)

// Addresses are the issuer and audience access tokens carry, after defaulting.
type Addresses struct {
	PublicURL string   // authn.gate.mount.public-url, trimmed
	Issuer    string   // authn.token.issuer, or PublicURL when empty
	Audience  []string // authn.token.audience without blank entries, or [Issuer] when empty
}

// Resolve reads authn.token.issuer, authn.token.audience and
// authn.gate.mount.public-url from r and applies the defaulting. A value that
// cannot be defaulted is an error wrapping authn.ErrInvalidConfig that names
// the item.
func Resolve(r config.Reader) (Addresses, error) {
	var inputs struct {
		Issuer   string   `config:"issuer"`
		Audience []string `config:"audience"`
	}
	if err := r.Decode(moduleKeyPrefix, &inputs); err != nil {
		return Addresses{}, err
	}
	var mount struct {
		PublicURL string `config:"public-url"`
	}
	if err := r.Decode(gateNamespace+".mount", &mount); err != nil {
		return Addresses{}, err
	}

	a := Addresses{
		PublicURL: strings.TrimSpace(mount.PublicURL),
		Issuer:    strings.TrimSpace(inputs.Issuer),
	}
	if a.Issuer == "" {
		a.Issuer = a.PublicURL
	}
	for _, entry := range inputs.Audience {
		if entry = strings.TrimSpace(entry); entry != "" {
			a.Audience = append(a.Audience, entry)
		}
	}
	if len(a.Audience) == 0 {
		if a.Issuer == "" {
			return Addresses{}, fmt.Errorf("%w: %s.%s is empty, and no %s.%s is configured to default it to",
				authn.ErrInvalidConfig, moduleKeyPrefix, audienceItem, gateNamespace, gatePublicURLItem)
		}
		a.Audience = []string{a.Issuer}
	}
	if a.Issuer == "" {
		return Addresses{}, fmt.Errorf("%w: %s.%s is empty, and an access token carries it as its issuer",
			authn.ErrInvalidConfig, moduleKeyPrefix, issuerItem)
	}
	return a, nil
}

// Within reports whether raw is an address within the audience: equal to one of
// its URLs, or under one with the same scheme, host and port, its path prefixed
// at a "/" boundary, and no query or fragment. An address carrying userinfo or a
// "." or ".." path segment is refused. The addresses are otherwise compared as
// written: nothing is normalised, so a trailing "/" is significant.
func (a Addresses) Within(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, "?#") {
		return false
	}
	target, err := url.Parse(raw)
	if err != nil || target.Host == "" || target.Opaque != "" || target.User != nil ||
		hasDotSegment(target.Path) {
		return false
	}
	for _, address := range a.Audience {
		base, err := url.Parse(address)
		if err != nil || base.Host == "" || base.Opaque != "" {
			continue
		}
		if target.Scheme != base.Scheme || !strings.EqualFold(target.Hostname(), base.Hostname()) ||
			portOf(target) != portOf(base) {
			continue
		}
		if pathWithin(base.Path, target.Path) {
			return true
		}
	}
	return false
}

// hasDotSegment reports whether path holds a "." or ".." segment. url.Parse
// decodes the path, so a percent-encoded segment is seen in its decoded form.
func hasDotSegment(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// pathWithin reports whether path is base itself or one under it, with the
// boundary at a "/".
func pathWithin(base, path string) bool {
	if !strings.HasPrefix(path, base) {
		return false
	}
	if len(path) == len(base) {
		return true
	}
	return strings.HasSuffix(base, "/") || path[len(base)] == '/'
}

// portOf returns the port an http or https URL's origin uses, the scheme's
// default included.
func portOf(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch u.Scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}
