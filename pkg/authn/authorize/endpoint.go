package authorize

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const typePrefix = "urn:speed:authn:"

// The request values and error codes the authorize endpoint reads and writes.
const (
	responseTypeCode = "code"
	pkceMethodS256   = "S256"

	errUnsupportedResponseType = "unsupported_response_type"
	errInvalidRequest          = "invalid_request"
	errInvalidTarget           = "invalid_target"
	errTemporarilyUnavailable  = "temporarily_unavailable"

	landingClientUnknown      = "client-unknown"
	landingRedirectMismatch   = "redirect-uri-mismatch"
	authorizeRequestParameter = "request"
)

func (p *product) mountRoutes() {
	mount.Declared(p.mounter, authorizeStartOperation, authorizePath,
		authorizeStartOperation.Handle(p.handleAuthorizeStart))
}

func (p *product) handleAuthorizeStart(ctx context.Context, in authorizeStartInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	c, err := p.clients.lookup(ctx, in.ClientID)
	if err != nil {
		if errors.Is(err, authn.ErrClientUnknown) {
			return p.landOnConsent(landingClientUnknown)
		}
		p.logger.Warn(diagnosticPrefix+ModuleName+": the client source could not answer",
			slog.String("cause", err.Error()))
		return nil, p.unavailableFault()
	}
	if in.RedirectURI == "" || !redirectMatches(c, in.RedirectURI) {
		return p.landOnConsent(landingRedirectMismatch)
	}
	if in.ResponseType != responseTypeCode {
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errUnsupportedResponseType), nil
	}
	if !validPKCE(in.CodeChallenge, in.CodeChallengeMethod) {
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errInvalidRequest), nil
	}
	if in.Resource != "" && !p.addresses.Within(in.Resource) {
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errInvalidTarget), nil
	}

	consent, ok := p.setting.consentPath()
	if !ok {
		return nil, p.unavailableFault()
	}
	id, err := p.store.createPending(ctx, pendingRequest{
		ClientID:      c.ID,
		ClientName:    c.Name,
		SelfDescribed: c.SelfDescribed,
		RedirectURI:   in.RedirectURI,
		CodeChallenge: in.CodeChallenge,
		State:         in.State,
		Resource:      in.Resource,
	})
	if err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the pending request could not be written",
			slog.String("cause", err.Error()))
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errTemporarilyUnavailable), nil
	}
	return speedhttp.RedirectReply(http.StatusSeeOther, consentPage(p.addresses.PublicURL, consent, id)), nil
}

// landOnConsent sends the user agent to the consent page with the failure code
// in the fragment. A consent page this module cannot name is a problem document.
func (p *product) landOnConsent(code string) (speedhttp.Reply, error) {
	path, ok := p.setting.consentPath()
	if !ok {
		return nil, p.unavailableFault()
	}
	landing := strings.TrimRight(p.addresses.PublicURL, "/") + path
	return speedhttp.RedirectReply(http.StatusSeeOther, mount.FailureLanding(landing, code, "")), nil
}

func (p *product) unavailableFault() error {
	return speedhttp.Fault{Status: http.StatusServiceUnavailable, Type: typePrefix + mount.CodeUnavailable}
}

// redirectToClient answers a 303 to the client's redirect URI carrying the
// error, the request's state when it gave one, and the issuer.
func redirectToClient(raw, state, issuer, code string) speedhttp.Reply {
	return redirectToClientValues(raw, issuer, url.Values{
		"error": {code},
		"state": optionalValue(state),
	})
}

func redirectToClientValues(raw, issuer string, values url.Values) speedhttp.Reply {
	u, err := url.Parse(raw)
	if err != nil {
		// The URI matched a registered one, so it parsed before; a failure here
		// is a defect, and answering no redirect is safer than an unparsed one.
		return speedhttp.RedirectReply(http.StatusSeeOther, raw)
	}
	query := u.Query()
	for name, entries := range values {
		for _, entry := range entries {
			if entry != "" {
				query.Set(name, entry)
			}
		}
	}
	query.Set("iss", issuer)
	u.RawQuery = query.Encode()
	u.Fragment, u.RawFragment = "", ""
	return speedhttp.RedirectReply(http.StatusSeeOther, u.String())
}

func optionalValue(value string) []string {
	if value == "" {
		return nil
	}
	return []string{value}
}

// consentPage is the public address of the consent page with the request
// identifier.
func consentPage(publicURL, path, id string) string {
	query := url.Values{authorizeRequestParameter: {id}}
	return strings.TrimRight(publicURL, "/") + path + "?" + query.Encode()
}

// validPKCE holds a challenge to the SHA-256 method: exactly one S256 challenge
// of 43 base64url characters.
func validPKCE(challenge, method string) bool {
	if method != pkceMethodS256 || len(challenge) != 43 {
		return false
	}
	for i := 0; i < len(challenge); i++ {
		ch := challenge[i]
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '-', ch == '_':
		default:
			return false
		}
	}
	return true
}
