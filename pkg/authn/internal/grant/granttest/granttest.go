// Package granttest is a grant.Registrar for tests: it records the handlers a
// test registers and never seals its table.
package granttest

import (
	"slices"
	"sync"

	"github.com/vislake/speed/pkg/authn/internal/grant"
)

const grantRefreshToken = "refresh_token"

// Registrar records registrations and answers the grant list the token endpoint
// would. It is safe for concurrent use.
type Registrar struct {
	mu       sync.Mutex
	handlers map[string]grant.Handler
}

var _ grant.Registrar = (*Registrar)(nil)

// New returns an empty Registrar.
func New() *Registrar {
	return &Registrar{handlers: make(map[string]grant.Handler)}
}

// Handle records h for grantType. It panics on a duplicate, on a built-in grant
// name and on a name outside the three grant constants.
func (r *Registrar) Handle(grantType string, h grant.Handler) {
	if isBuiltIn(grantType) {
		panic("granttest: " + grantType + " is a grant the endpoint implements itself")
	}
	if !registrable(grantType) {
		panic("granttest: " + grantType + " is not a grant a module may register")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.handlers == nil {
		r.handlers = make(map[string]grant.Handler)
	}
	if _, taken := r.handlers[grantType]; taken {
		panic("granttest: " + grantType + " is registered twice")
	}
	r.handlers[grantType] = h
}

// Grants returns the two built-in grants plus the registered ones, ascending.
func (r *Registrar) Grants() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{grant.ClientCredentials, grantRefreshToken}
	for grantType := range r.handlers {
		if !slices.Contains(out, grantType) {
			out = append(out, grantType)
		}
	}
	slices.Sort(out)
	return out
}

// Handler returns the handler registered for grantType.
func (r *Registrar) Handler(grantType string) (grant.Handler, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.handlers[grantType]
	return h, ok
}

// isBuiltIn reports whether grantType names a grant the token endpoint
// implements itself.
func isBuiltIn(grantType string) bool {
	return grantType == grant.ClientCredentials || grantType == grantRefreshToken
}

// registrable reports whether a module may register grantType.
func registrable(grantType string) bool {
	return grantType == grant.AuthorizationCode ||
		grantType == grant.TokenExchange ||
		grantType == grant.ClientCredentials
}
