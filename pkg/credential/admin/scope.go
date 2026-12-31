package admin

import (
	"context"
	"net/http"
	"slices"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// ownerInScope reports whether an object owned by owner lies within what g
// lets caller, the effective account, reach: the tenant group reaches what the
// tenant owns, the self-service group what caller owns.
func ownerInScope(g group, caller authn.AccountID, owner credential.Owner) bool {
	switch g {
	case tenantGroup:
		return owner.User == ""
	case selfGroup:
		return caller != "" && owner.User == string(caller)
	default:
		return false
	}
}

// groupOwner is the owner g creates and lists credentials under for caller.
func groupOwner(g group, caller authn.AccountID) credential.Owner {
	if g == selfGroup {
		return credential.Owner{User: string(caller)}
	}
	return credential.Owner{}
}

func notFound() error {
	return speedhttp.Fault{Status: http.StatusNotFound, Type: typePrefix + notFoundCode}
}

// credentialInScope reads the credential id names and returns it when it lies
// within cl's group. One outside it answers the same not-found fault as one
// that does not exist; any other failure is mapped by failureOf.
func (p *product) credentialInScope(ctx context.Context, cl caller, id string) (credential.Credential, error) {
	found, err := p.credentials.Get(ctx, id)
	if err != nil {
		return credential.Credential{}, failureOf(p.logger, "reading the credential", err)
	}
	if !ownerInScope(cl.group, cl.account(), found.Owner) {
		return credential.Credential{}, notFound()
	}
	return found, nil
}

// listInScope lists the credentials of cl's group, of kind when it is not
// empty, and drops any row the core returns outside the group's scope.
func (p *product) listInScope(ctx context.Context, cl caller, kind string) ([]credential.Credential, error) {
	owner := cl.owner()
	rows, err := p.credentials.List(ctx, credential.ListQuery{Owner: &owner, Kind: kind})
	if err != nil {
		return nil, failureOf(p.logger, "listing the credentials", err)
	}
	return slices.DeleteFunc(rows, func(row credential.Credential) bool {
		return !ownerInScope(cl.group, cl.account(), row.Owner)
	}), nil
}
