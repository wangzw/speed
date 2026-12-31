package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// group is the route group a credential route belongs to.
type group int

const (
	tenantGroup group = iota + 1
	selfGroup
)

const (
	realmKey        = "credential.admin.realm"
	tenantParam     = "tenant"
	credentialParam = "id"
)

// caller is what the access pipeline established about a request it let
// through.
type caller struct {
	identity authn.Identity
	group    group
}

// account is the effective account: for an impersonation, the impersonated one.
func (c caller) account() authn.AccountID { return c.identity.Account() }

// owner is the owner the caller's group creates and lists credentials under.
func (c caller) owner() credential.Owner { return groupOwner(c.group, c.account()) }

type (
	callerKey     struct{}
	credentialKey struct{}
)

func withCaller(ctx context.Context, cl caller) context.Context {
	return context.WithValue(ctx, callerKey{}, cl)
}

// callerFrom returns the caller guardRoute placed in the request context.
func callerFrom(ctx context.Context) (caller, bool) {
	cl, ok := ctx.Value(callerKey{}).(caller)
	return cl, ok
}

func withScopedCredential(ctx context.Context, found credential.Credential) context.Context {
	return context.WithValue(ctx, credentialKey{}, found)
}

// scopedCredentialFrom returns the credential guardCredentialRoute read and
// held to the caller's group.
func scopedCredentialFrom(ctx context.Context) (credential.Credential, bool) {
	found, ok := ctx.Value(credentialKey{}).(credential.Credential)
	return found, ok
}

func withRealm(endpoint string, handler gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(realmKey, endpoint)
		handler(c)
	}
}

func realmOf(c *gin.Context) string {
	if v, ok := c.Get(realmKey); ok {
		if name, ok := v.(string); ok {
			return name
		}
	}
	return ""
}

func writeNoIdentity401(c *gin.Context, realm string) {
	realm = quoteRealm(realm)
	c.Header("WWW-Authenticate", `Bearer realm="`+realm+`", Cookie realm="`+realm+`"`)
	speedhttp.Fail(c, speedhttp.Problem{Status: http.StatusUnauthorized})
}

func quoteRealm(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		switch ch := name[i]; ch {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteByte(ch)
		case '\r', '\n':
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func refuse(c *gin.Context, err error) {
	fault, ok := errors.AsType[speedhttp.Fault](err)
	if !ok {
		fault = speedhttp.Fault{Status: http.StatusInternalServerError}
	}
	speedhttp.Fail(c, fault.Problem())
}

func permissionFor(write bool) authz.Permission {
	if write {
		return PermissionManage
	}
	return PermissionRead
}

// guardRoute wraps next in the access checks both groups share, short of the
// scope check. A request that passes reaches next with its caller in the
// request context; one that fails is answered here.
func (p *product) guardRoute(g group, write bool, next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		cl, ok := p.admit(c, g, write)
		if !ok {
			return
		}
		c.Request = c.Request.WithContext(withCaller(c.Request.Context(), cl))
		next(c)
	}
}

// guardCredentialRoute is guardRoute for a route whose path names a
// credential: it also holds that credential to the group's scope and hands it
// to next in the request context.
func (p *product) guardCredentialRoute(g group, write bool, next gin.HandlerFunc) gin.HandlerFunc {
	return p.guardRoute(g, write, func(c *gin.Context) {
		ctx := c.Request.Context()
		cl, _ := callerFrom(ctx)
		found, err := p.credentialInScope(ctx, cl, c.Param(credentialParam))
		if err != nil {
			refuse(c, err)
			return
		}
		c.Request = c.Request.WithContext(withScopedCredential(ctx, found))
		next(c)
	})
}

// admit runs the checks in an order that is part of the contract: the first
// that fails writes the answer.
func (p *product) admit(c *gin.Context, g group, write bool) (caller, bool) {
	id, ok := authn.FromContext(c.Request.Context())
	if !ok {
		writeNoIdentity401(c, realmOf(c))
		return caller{}, false
	}
	if g == selfGroup {
		if err := p.requireMember(c.Request.Context(), id); err != nil {
			refuse(c, err)
			return caller{}, false
		}
		if write && id.Impersonating() {
			speedhttp.Fail(c, speedhttp.Problem{
				Status: http.StatusForbidden,
				Type:   authn.ImpersonationRestrictedProblemType,
			})
			return caller{}, false
		}
	}
	if write && !p.requireVerifiedActor(c, id) {
		return caller{}, false
	}
	if g == tenantGroup &&
		!p.guard.RequirePermissionIn(c, permissionFor(write), authz.Domain(c.Param(tenantParam))) {
		return caller{}, false
	}
	return caller{identity: id, group: g}, true
}

// serviceCaller reports whether the request comes from a service account, a
// workload or a subject of the static table rather than a user account.
func serviceCaller(id authn.Identity, account authn.AccountID) bool {
	methods := id.Methods()
	return account.IsStatic() || slices.Contains(methods, authn.MethodClientSecret) ||
		slices.Contains(methods, authn.MethodWorkload)
}

func (p *product) requireMember(ctx context.Context, id authn.Identity) error {
	account := id.Account()
	if account == "" || serviceCaller(id, account) {
		return userRequired()
	}
	tenantID, ok := tenant.FromContext(ctx)
	if !ok {
		return notFound()
	}
	member, present, err := p.memberships.Membership(ctx, string(tenantID), account)
	if err != nil {
		p.logger.Error(ModuleName+": the membership could not be read, so the request was not carried out",
			slog.String("cause", err.Error()))
		return speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	if !present || !member.Active {
		return notFound()
	}
	return nil
}

func (p *product) requireVerifiedActor(c *gin.Context, id authn.Identity) bool {
	actor := id.Actor()
	if actor == "" || serviceCaller(id, actor) {
		return true
	}
	status, err := p.verification.SignupStateOf(c.Request.Context(), actor)
	switch {
	case errors.Is(err, authn.ErrAccountNotFound):
		return true
	case err != nil:
		p.logger.Error(ModuleName+": the signup state could not be read, so the write was not carried out",
			slog.String("cause", err.Error()))
		speedhttp.Fail(c, speedhttp.Problem{Status: http.StatusServiceUnavailable})
		return false
	}
	if status.State == authn.SignupPending {
		speedhttp.Fail(c, speedhttp.Problem{
			Status: http.StatusForbidden,
			Type:   authn.ContactRequiredProblemType,
		})
		return false
	}
	return true
}
