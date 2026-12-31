package admin

import (
	"slices"

	"github.com/vislake/speed/pkg/credential"
)

type (
	authBeginInput interface {
		beginBody() authBeginBody
	}
	authCompleteInput interface {
		callback() (state, code string)
	}
	authSessionInput interface {
		sessionID() string
	}
)

// authBeginBody is a begin request's body, the same in both groups.
type authBeginBody struct {
	provider    string
	flow        string
	name        string
	description string
	scopes      []string
	credential  string
}

func (in tenantAuthBeginInput) beginBody() authBeginBody {
	return authBeginBody{in.Provider, in.Flow, in.Name, in.Description, in.Scopes, in.Credential}
}

func (in selfAuthBeginInput) beginBody() authBeginBody {
	return authBeginBody{in.Provider, in.Flow, in.Name, in.Description, in.Scopes, in.Credential}
}

func (in tenantAuthCompleteInput) callback() (state, code string) { return in.State, in.Code }

func (in selfAuthCompleteInput) callback() (state, code string) { return in.State, in.Code }

func (in tenantAuthInput) sessionID() string { return in.Auth }

func (in selfAuthInput) sessionID() string { return in.Auth }

var authFlows = []credential.Flow{credential.FlowCode, credential.FlowDevice}

func (b authBeginBody) check() error {
	if isBlank(b.provider) || !slices.Contains(authFlows, credential.Flow(b.flow)) {
		return invalidRequest()
	}
	if b.credential == "" && isBlank(b.name) {
		return invalidRequest()
	}
	return nil
}

// request is the AuthRequest the body asks for, short of the owner, the
// creator, the unattended permission and the new credential's identifier.
func (b authBeginBody) request() credential.AuthRequest {
	return credential.AuthRequest{
		Provider:    b.provider,
		Flow:        credential.Flow(b.flow),
		Name:        b.name,
		Description: b.description,
		Scopes:      b.scopes,
		Credential:  b.credential,
	}
}

func checkCallback(state string) error {
	if isBlank(state) {
		return invalidRequest()
	}
	return nil
}
