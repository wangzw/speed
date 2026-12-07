package authorize

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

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

	maxStateBytes    = 1024
	maxResourceBytes = 1024
)

// The parameters the authorize endpoint reads.
var authorizeParameters = []string{
	"response_type", "client_id", "redirect_uri", "code_challenge",
	"code_challenge_method", "state", "resource", "scope",
}

// repeatedParamsKey tags a request context with the query parameters that
// appeared more than once.
type repeatedParamsKey struct{}

func repeatedQuery(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		repeated := map[string]bool{}
		for name, values := range c.Request.URL.Query() {
			if len(values) > 1 {
				repeated[name] = true
			}
		}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), repeatedParamsKey{}, repeated))
		next(c)
	}
}

func repeatedParams(ctx context.Context) map[string]bool {
	repeated, _ := ctx.Value(repeatedParamsKey{}).(map[string]bool)
	return repeated
}

func repeatedOther(repeated map[string]bool) bool {
	for _, name := range authorizeParameters {
		if name == "client_id" || name == "redirect_uri" {
			continue
		}
		if repeated[name] {
			return true
		}
	}
	return false
}

func (p *product) mountRoutes() {
	mount.Declared(p.mounter, authorizeStartOperation, authorizePath,
		repeatedQuery(authorizeStartOperation.Handle(p.handleAuthorizeStart)))
	p.mountConsentRoutes()
}

func (p *product) handleAuthorizeStart(ctx context.Context, in authorizeStartInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	repeated := repeatedParams(ctx)
	if repeated["client_id"] {
		return p.landOnConsent(authn.ErrClientUnknown)
	}
	c, err := p.clients.lookup(ctx, in.ClientID)
	if err != nil {
		if errors.Is(err, authn.ErrClientUnknown) {
			return p.landOnConsent(err)
		}
		p.logger.Warn(diagnosticPrefix+ModuleName+": the client source could not answer",
			slog.String("cause", err.Error()))
		return nil, p.unavailableFault()
	}
	if repeated["redirect_uri"] || in.RedirectURI == "" || !redirectMatches(c, in.RedirectURI) {
		return p.landOnConsent(authn.ErrRedirectMismatch)
	}
	if repeatedOther(repeated) {
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errInvalidRequest), nil
	}
	if in.ResponseType != responseTypeCode {
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errUnsupportedResponseType), nil
	}
	if !validPKCE(in.CodeChallenge, in.CodeChallengeMethod) || len(in.State) > maxStateBytes {
		return redirectToClient(in.RedirectURI, in.State, p.addresses.Issuer, errInvalidRequest), nil
	}
	if in.Resource != "" && (len(in.Resource) > maxResourceBytes || !p.addresses.Within(in.Resource)) {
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
// the cause names in the fragment. A consent page this module cannot name is a
// problem document.
func (p *product) landOnConsent(cause error) (speedhttp.Reply, error) {
	code := landingClientUnknown
	if errors.Is(cause, authn.ErrRedirectMismatch) {
		code = landingRedirectMismatch
	}
	path, ok := p.setting.consentPath()
	if !ok {
		return nil, p.unavailableFault()
	}
	landing := strings.TrimRight(p.addresses.PublicURL, "/") + path
	return speedhttp.RedirectReply(http.StatusSeeOther, mount.FailureLanding(landing, code, "")), nil
}

func (p *product) unavailableFault() error {
	return fmt.Errorf("%w: %w", authn.ErrUnavailable,
		speedhttp.Fault{Status: http.StatusServiceUnavailable, Type: typePrefix + mount.CodeUnavailable})
}

// redirectToClient answers a 303 to the client's redirect URI carrying the
// error, the request's state when it gave one, and the issuer.
func redirectToClient(raw, state, issuer, code string) speedhttp.Reply {
	return speedhttp.RedirectReply(http.StatusSeeOther,
		clientRedirectURL(raw, state, issuer, url.Values{"error": {code}}))
}

func clientRedirectURL(raw, state, issuer string, values url.Values) string {
	u, err := url.Parse(raw)
	if err != nil {
		// The URI matched a registered one, so it parsed before; a failure here
		// is a defect, and answering no redirect is safer than an unparsed one.
		return raw
	}
	appended := make(url.Values, len(values)+2)
	for name, entries := range values {
		for _, entry := range entries {
			if entry != "" {
				appended.Set(name, entry)
			}
		}
	}
	if state != "" {
		appended.Set("state", state)
	}
	appended.Set("iss", issuer)
	// The registered redirect URI's query is kept verbatim, `;` included, and
	// the response parameters are appended without re-encoding the original
	// (RFC 6749 §3.1.2).
	u.RawQuery = appendQuery(u.RawQuery, appended.Encode())
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

func appendQuery(base, extra string) string {
	switch {
	case base == "":
		return extra
	case extra == "":
		return base
	default:
		return base + "&" + extra
	}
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
