package token

import (
	"context"
	"errors"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/verdict"
)

func (r *rig) serviceSession() authn.SessionID {
	id := authn.SessionID("sess-service-1")
	r.sessions.put(id, authn.SessionStatus{Active: true, Account: account, Kind: authn.SessionService})
	r.sessions.forResult = id
	return id
}

// TestIssueClientSecretRequiresAndCarriesABoundTenant checks the Issue rule for
// client-secret method sets: a bound tenant is required, a valid one becomes
// the tenant claim, and a malformed one is refused.
func TestIssueClientSecretRequiresAndCarriesABoundTenant(t *testing.T) {
	r := newRig(t)
	in := authn.IssueToken{
		Account:     account,
		Session:     authn.SessionID("sess-svc"),
		Methods:     []authn.Method{authn.MethodClientSecret},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    epoch,
		ClientID:    account.String(),
		BoundTenant: "",
	}
	if _, err := r.p.Issue(context.Background(), in); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Fatalf("Issue without a bound tenant gave %v, want ErrInvalidArgument", err)
	}
	in.BoundTenant = "tenant-a"
	access, err := r.p.Issue(context.Background(), in)
	if err != nil {
		t.Fatalf("Issue with a bound tenant: %v", err)
	}
	if claims := r.issuedClaims(access.Value); claims["tenant"] != "tenant-a" {
		t.Errorf("tenant claim = %v, want tenant-a", claims["tenant"])
	}
	in.BoundTenant = "not tenant shaped"
	if _, err := r.p.Issue(context.Background(), in); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("Issue with a malformed tenant gave %v, want ErrInvalidArgument", err)
	}
	in.BoundTenant = "tenant-a"
	in.Actor = "acct-admin"
	if _, err := r.p.Issue(context.Background(), in); !errors.Is(err, authn.ErrInvalidArgument) {
		t.Errorf("Issue with an actor and a bound tenant gave %v, want ErrInvalidArgument", err)
	}
}

func serviceClaims(tenant string) map[string]any {
	claims := vfyClaims()
	claims["amr"] = []string{string(authn.MethodClientSecret)}
	claims["tenant"] = tenant
	return claims
}

func serviceStatus() authn.SessionStatus {
	return authn.SessionStatus{
		Active:      true,
		Account:     vfyAlice,
		Kind:        authn.SessionService,
		BoundTenant: "tenant-row",
		Methods:     []authn.Method{authn.MethodClientSecret},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    vfyNow,
	}
}

// TestServiceTokenVerifyTakesBoundTenantFromRowOrClaim checks the service branch
// of Verify: with the session check on the row supplies the bound tenant, and
// with the check off the token's own tenant claim does.
func TestServiceTokenVerifyTakesBoundTenantFromRowOrClaim(t *testing.T) {
	v := newVfy(t)
	v.sess.status = serviceStatus()
	got := principalOf(v.verify(v.sign(serviceClaims("tenant-row"), v.header())))
	if got.BoundTenant != "tenant-row" {
		t.Errorf("with the session check on, bound tenant = %q, want the row's tenant-row", got.BoundTenant)
	}
	if len(got.Methods) != 1 || got.Methods[0] != authn.MethodClientSecret || got.Assurance != authn.AssuranceSingle {
		t.Errorf("service principal = %+v, want client-secret single", got)
	}

	v = newVfy(t)
	v.st.setBool(checkSessionPath, false)
	v.sess.status.Active = false
	got = principalOf(v.verify(v.sign(serviceClaims("tenant-claim"), v.header())))
	if got.BoundTenant != "tenant-claim" {
		t.Errorf("with the session check off, bound tenant = %q, want the claim's tenant-claim", got.BoundTenant)
	}
}

// TestServiceTokenIsDeniedWithoutAClientCredentialsGrant checks that a service
// token is refused while the sealed grant table has no client_credentials
// handler, whether check-session is on or off.
func TestServiceTokenIsDeniedWithoutAClientCredentialsGrant(t *testing.T) {
	for _, checkSession := range []bool{true, false} {
		name := "check-session on"
		if !checkSession {
			name = "check-session off"
		}
		t.Run(name, func(t *testing.T) {
			v := newVfy(t)
			if !checkSession {
				v.st.setBool(checkSessionPath, false)
			}
			v.sess.status = serviceStatus()
			delete(v.p.grantsHandlers, grant.ClientCredentials)
			v.p.sealGrants()
			requireDenied(t, v.verify(v.sign(serviceClaims("tenant-row"), v.header())))

			allowed := newVfy(t)
			if !checkSession {
				allowed.st.setBool(checkSessionPath, false)
			}
			allowed.sess.status = serviceStatus()
			if got := outcomeOf(allowed.verify(allowed.sign(serviceClaims("tenant-row"), allowed.header()))); got != verdict.Authenticated {
				t.Errorf("with the grant registered the service token outcome is %v, want authenticated", got)
			}
		})
	}
}

// TestServiceTokenWithoutABoundTenantIsDenied checks that a service token with
// no bound tenant is refused with check-session on and off.
func TestServiceTokenWithoutABoundTenantIsDenied(t *testing.T) {
	for _, checkSession := range []bool{true, false} {
		name := "check-session on"
		if !checkSession {
			name = "check-session off"
		}
		t.Run(name, func(t *testing.T) {
			v := newVfy(t)
			if !checkSession {
				v.st.setBool(checkSessionPath, false)
			}
			v.sess.status = serviceStatus()
			v.sess.status.BoundTenant = ""
			requireDenied(t, v.verify(v.sign(serviceClaims(""), v.header())))
		})
	}
}
