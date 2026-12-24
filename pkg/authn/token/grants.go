package token

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	operationAuthorizationCode = "authorization-code"
	operationTokenExchange     = "token-exchange"
)

var grantOperationValues = map[string]string{
	grant.AuthorizationCode: operationAuthorizationCode,
	grant.TokenExchange:     operationTokenExchange,
	grant.ClientCredentials: operationClientCredentials,
}

var _ grant.Registrar = (*product)(nil)

// grantPhase is where the registration table sits in the window Migrate opens
// and Start seals.
type grantPhase uint8

const (
	grantsShut grantPhase = iota
	grantsOpen
	grantsSealed
)

// Handle registers h for grantType. It panics before Migrate opens the window,
// after Start seals it, on a duplicate, on the built-in refresh_token name and
// on a name outside the three grant constants.
func (p *product) Handle(grantType string, h grant.Handler) {
	p.grantsMu.Lock()
	defer p.grantsMu.Unlock()

	switch p.grantsPhase {
	case grantsShut:
		panic(fmt.Sprintf("%s: Handle(%q) was called before the grant registration window opened; "+
			"a module registers from its Init callback", ModuleName, grantType))
	case grantsSealed:
		panic(fmt.Sprintf("%s: Handle(%q) was called after the grant registration window closed in Start",
			ModuleName, grantType))
	}

	if grantType == grantRefreshToken {
		panic(fmt.Sprintf("%s: Handle(%q) names a grant the endpoint implements itself", ModuleName, grantType))
	}
	switch grantType {
	case grant.AuthorizationCode, grant.TokenExchange, grant.ClientCredentials:
	default:
		panic(fmt.Sprintf("%s: Handle(%q) names a grant outside the set a module may register",
			ModuleName, grantType))
	}

	if _, taken := p.grantsHandlers[grantType]; taken {
		panic(fmt.Sprintf("%s: Handle(%q) registered a grant that is already registered", ModuleName, grantType))
	}
	if p.grantsHandlers == nil {
		p.grantsHandlers = make(map[string]grant.Handler)
	}
	p.grantsHandlers[grantType] = h
}

// Grants lists the grants the endpoint accepts, the built-in refresh_token
// included, in ascending order. It panics before Start seals the table.
func (p *product) Grants() []string {
	p.grantsMu.Lock()
	defer p.grantsMu.Unlock()
	if p.grantsPhase != grantsSealed {
		panic(ModuleName + ": Grants() was called before Start sealed the grant registration table")
	}
	return slices.Clone(p.grantsNames)
}

// openGrants opens the registration window.
func (p *product) openGrants() {
	p.grantsMu.Lock()
	defer p.grantsMu.Unlock()
	p.grantsPhase = grantsOpen
	p.clientCredentialsAvailable.Store(false)
}

// sealGrants freezes the registration table.
func (p *product) sealGrants() {
	p.grantsMu.Lock()
	defer p.grantsMu.Unlock()
	p.grantsPhase = grantsSealed
	names := []string{grantRefreshToken}
	for grantType := range p.grantsHandlers {
		names = append(names, grantType)
	}
	slices.Sort(names)
	p.grantsNames = names
	p.clientCredentialsAvailable.Store(p.grantsHandlers[grant.ClientCredentials] != nil)
}

// grantHandler returns the handler registered for grantType; nothing dispatches
// to a registered grant before the seal.
func (p *product) grantHandler(grantType string) (grant.Handler, bool) {
	p.grantsMu.Lock()
	defer p.grantsMu.Unlock()
	if p.grantsPhase != grantsSealed {
		return nil, false
	}
	h, ok := p.grantsHandlers[grantType]
	return h, ok
}

// serveRegisteredGrant hands a request to a registered handler and writes the
// answer, recording the operation the grant stands for.
func (p *product) serveRegisteredGrant(ctx context.Context, in tokenIssueInput, meta *speedhttp.Meta,
	h grant.Handler,
) speedhttp.Reply {
	credential := clientCredentialFrom(ctx)
	response, err := h(ctx, grant.Request{
		Form:         grantForm(ctx),
		Client:       authn.ClientInfo{IP: clientIP(meta), UserAgent: userAgentFrom(ctx)},
		ClientID:     credential.id,
		ClientSecret: credential.secret,
	})
	if err != nil {
		failure, _ := registeredGrantFailure(err)
		outcome := outcomeInvalid
		if failure.code == errTemporarilyUnavail {
			outcome = outcomeUnavailable
		}
		p.recordOperation(ctx, grantOperationValues[in.GrantType], outcome)
		return p.answerRegisteredGrantError(ctx, err)
	}
	p.recordOperation(ctx, grantOperationValues[in.GrantType], outcomeOK)
	return grantSuccess(response, p.clock.Now())
}

type grantFormKey struct{}

// withGrantForm carries the request body's declared form to a registered
// handler, apart from the client credential an Authorization: Basic header
// contributes.
func withGrantForm(ctx context.Context, form url.Values) context.Context {
	return context.WithValue(ctx, grantFormKey{}, form)
}

// grantForm is the declared form as a registered handler reads it: the request
// body's fields, with the first value kept, and none of the Basic header's.
func grantForm(ctx context.Context) url.Values {
	form, _ := ctx.Value(grantFormKey{}).(url.Values)
	return form.Clone()
}

// grantSuccess writes a registered grant's success body, carrying each optional
// member only when the handler set it.
func grantSuccess(response grant.Response, now time.Time) speedhttp.Reply {
	body := AuthnTokenResponse{
		AccessToken: response.Access.Value,
		TokenType:   bearerType,
		ExpiresIn:   expiresInSeconds(response.Access.ExpiresAt, now),
		IssuedType:  response.IssuedType,
	}
	if response.Refresh != nil {
		body.RefreshToken = response.Refresh.Value
	}
	return speedhttp.JSONReply(http.StatusOK, body)
}

// registeredGrantFailure maps a registered handler's error to the endpoint's
// answer by sentinel. A false second result means the error is outside the
// sentinels and is a handler defect.
func registeredGrantFailure(err error) (grantFailure, bool) {
	switch {
	case errors.Is(err, grant.ErrInvalidRequest), errors.Is(err, authn.ErrWorkloadRejected),
		errors.Is(err, authn.ErrTokenInvalid):
		return grantFailure{status: http.StatusBadRequest, code: errInvalidRequest}, true
	case errors.Is(err, authn.ErrThrottled):
		var throttled *authn.ThrottledError
		if errors.As(err, &throttled) {
			return grantFailure{status: http.StatusUnauthorized, code: errInvalidClient, retry: throttled.RetryAfter}, true
		}
		return grantFailure{status: http.StatusUnauthorized, code: errInvalidClient}, true
	case errors.Is(err, grant.ErrInvalidClient):
		return grantFailure{status: http.StatusUnauthorized, code: errInvalidClient}, true
	case errors.Is(err, authn.ErrInvalidGrant), errors.Is(err, authn.ErrSessionRevoked):
		return grantFailure{status: http.StatusBadRequest, code: errInvalidGrant}, true
	case errors.Is(err, authn.ErrInvalidTarget):
		return grantFailure{status: http.StatusBadRequest, code: errInvalidTarget}, true
	case errors.Is(err, authn.ErrUnavailable), errors.Is(err, authn.ErrNoSigningKey):
		return grantFailure{status: http.StatusServiceUnavailable, code: errTemporarilyUnavail}, true
	default:
		return grantFailure{status: http.StatusServiceUnavailable, code: errTemporarilyUnavail}, false
	}
}

// answerRegisteredGrantError writes the mapped answer and logs the cause, at
// Error when the error is a handler defect.
func (p *product) answerRegisteredGrantError(ctx context.Context, err error) speedhttp.Reply {
	failure, known := registeredGrantFailure(err)
	switch {
	case !known:
		p.logCause(ctx, "the token endpoint could not serve the request", slog.LevelError, err)
	case failure.code == errTemporarilyUnavail:
		p.logCause(ctx, "the token endpoint could not serve the request", slog.LevelWarn, err)
	default:
		p.logCause(ctx, "the registered grant refused the request", slog.LevelInfo, err)
	}
	if failure.code == errInvalidClient {
		return p.invalidClient(ctx, failure.retry)
	}
	return oauthReply(failure.status, failure.code)
}

func clientIP(meta *speedhttp.Meta) string {
	if meta == nil {
		return ""
	}
	return meta.ClientIP
}

type userAgentKey struct{}

// withUserAgent carries the request's User-Agent to a registered handler, whose
// typed input holds only the form.
func withUserAgent(ctx context.Context, agent string) context.Context {
	return context.WithValue(ctx, userAgentKey{}, agent)
}

func userAgentFrom(ctx context.Context) string {
	agent, _ := ctx.Value(userAgentKey{}).(string)
	return agent
}
