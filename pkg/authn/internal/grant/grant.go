// Package grant is the token endpoint's registration point for the grants a
// module other than authn.token implements. It is visible under pkg/authn only:
// a module declares the Registrar requirement and registers its handler in Init,
// and the token module seals the table at Start.
package grant

import (
	"context"
	"errors"
	"net/url"

	"github.com/vislake/speed/pkg/authn"
)

// The grant types a module may register.
const (
	AuthorizationCode = "authorization_code"
	TokenExchange     = "urn:ietf:params:oauth:grant-type:token-exchange" //nolint:gosec // G101: an OAuth grant type URN, not a credential.
)

// Request is the part of a token endpoint request a handler receives.
type Request struct {
	// Form holds the request body's declared fields, first value of each. The
	// Basic header's client credential is never folded in, so a client sending
	// one still sees its own form's client_id and no client_secret.
	Form   url.Values
	Client authn.ClientInfo // the caller's address and user agent
}

// Response is what a handler hands back for the token module to write.
type Response struct {
	Access     authn.AccessToken
	Refresh    *authn.RefreshToken // nil when no refresh token is issued
	IssuedType string              // the token exchange's issued_token_type, empty otherwise
}

// Handler serves one grant. Its error maps by sentinel to the endpoint's error
// value; a handler writes no response.
type Handler func(ctx context.Context, r Request) (Response, error)

// Registrar is the registration point authn.token delivers exclusively. Handle
// panics outside the registration window, on a duplicate, on a built-in grant
// name and on a name outside the two constants; Grants panics before the table
// is sealed.
type Registrar interface {
	Handle(grantType string, h Handler)
	Grants() []string
}

// ErrInvalidRequest reports a request the handler refuses, and maps to
// invalid_request.
var ErrInvalidRequest = errors.New("grant: invalid request")
