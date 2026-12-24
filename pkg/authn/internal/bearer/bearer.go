// Package bearer is the token module's registration point for the bearer
// credential prefixes a module other than authn.token verifies. It is visible
// under pkg/authn only: a module declares the Registrar requirement, calls
// HandlePrefix in its Init, and the token module seals the table at Start. A
// bearer credential that starts with a registered prefix never reaches JWT
// parsing; it goes whole to the handler that registered the prefix.
package bearer

import (
	"context"

	"github.com/vislake/speed/pkg/authn"
)

// Presented is a registrant's conclusion about one bearer credential: the
// account and session it names, and the bound tenant the session carries.
type Presented struct {
	Account     authn.AccountID
	Session     authn.SessionID
	BoundTenant string
}

// Handler checks one bearer credential that starts with the handler's
// registered prefix. It returns a Presented whose Account, Session and
// BoundTenant are all non-empty. A credential that does not hold returns
// authn.ErrTokenInvalid; a dependency that cannot answer returns
// authn.ErrUnavailable. An error's text must not contain the credential. The
// credential arrives whole and unchanged; the client carries the peer address
// as IP and an empty UserAgent.
type Handler func(ctx context.Context, credential string, client authn.ClientInfo) (Presented, error)

// Registrar is the registration point authn.token delivers exclusively.
// HandlePrefix panics outside the registration window, on a duplicate, when
// one prefix is a prefix of another, and on a prefix outside
// ^[a-z][a-z0-9]*(_[a-z0-9]+)*_$.
type Registrar interface {
	HandlePrefix(prefix string, h Handler)
}
