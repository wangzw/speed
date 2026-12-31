package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/configtest"
	"github.com/vislake/speed/pkg/internal/dbtest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	tenantcatalog "github.com/vislake/speed/pkg/tenant/catalog"
)

const (
	rigTenant                       = "acme"
	memberAccount   authn.AccountID = authntest.DefaultAccount
	operatorAccount authn.AccountID = "operator-account"
	otherAccount    authn.AccountID = "other-account"

	typeNotFound     = typePrefix + notFoundCode
	typeUserRequired = typePrefix + userRequiredCode
)

// enterTenant returns a context the tenant roster entered into id, the only
// way a context comes to carry a tenant.
func enterTenant(t *testing.T, id tenant.ID) context.Context {
	t.Helper()
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "roster.db"), nil)
	handle := database.DB()
	if err := handle.Exec(`CREATE TABLE tenants (
		id     TEXT    NOT NULL PRIMARY KEY,
		name   TEXT    NOT NULL UNIQUE,
		status INTEGER NOT NULL DEFAULT 0)`).Error; err != nil {
		t.Fatalf("creating the tenants table: %v", err)
	}
	if err := handle.Exec(`INSERT INTO tenants (id, name, status) VALUES (?, ?, 1)`,
		string(id), string(id)).Error; err != nil {
		t.Fatalf("registering the tenant %q: %v", id, err)
	}

	stand := standIn("stand-in.roster.db", database, (*db.Database)(nil))
	logging := standIn("stand-in.roster.logging", loggerStub{logger: discardLogger()}, (*log.Logger)(nil))
	modules := []core.Module{tenantcatalog.Module(), stand, logging}
	reader := configtest.Reader(t, "{}", modules...)

	reg := core.New()
	reg.Register(config.Module())
	for _, module := range modules {
		reg.Register(module)
	}
	reg.Supply(reader, config.ModuleName)

	var entered context.Context
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{tenantcatalog.ModuleName, stand.Name, logging.Name},
		Action: func(ctx context.Context, reg *core.Registry) error {
			roster, err := core.Resolve[tenant.Catalog](reg)
			if err != nil {
				return err
			}
			entered, err = roster.Enter(ctx, id)
			return err
		},
	})
	if err != nil {
		t.Fatalf("entering the tenant %q: %v", id, err)
	}
	return entered
}

// actorVerification is a stubVerification that also records whose state was
// read.
type actorVerification struct {
	stubVerification
	accounts []authn.AccountID
}

func (v *actorVerification) SignupStateOf(ctx context.Context, id authn.AccountID) (authn.SignupStatus, error) {
	v.mu.Lock()
	v.accounts = append(v.accounts, id)
	v.mu.Unlock()
	return v.stubVerification.SignupStateOf(ctx, id)
}

func (v *actorVerification) answer(state authn.SignupState, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.state, v.err = state, err
}

func (v *actorVerification) readFor() []authn.AccountID {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.accounts)
}

func (m *stubMemberships) asked() []membershipQuestion {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.questions)
}

func (m *stubMemberships) answer(member authn.Membership, present bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.member, m.present, m.err = member, present, err
}

func (g *stubGuard) decisions() ([]authz.Permission, []authz.Domain) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asked), slices.Clone(g.domains)
}

func (g *stubGuard) setAllow(allow bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.allow = allow
}

// accessRig drives guardRoute and guardCredentialRoute over the product rig's
// stubs, inside the tenant acme, with acme in the path.
type accessRig struct {
	*productRig
	t            *testing.T
	memberships  *stubMemberships
	verification *actorVerification
	base         context.Context
	tenantPath   string

	reached        int
	seen           caller
	seenCredential credential.Credential
	hadCredential  bool
}

func activeMember() authn.Membership {
	return authn.Membership{Account: memberAccount, Tenant: rigTenant, Active: true}
}

func newAccessRig(t *testing.T) *accessRig {
	t.Helper()
	r := &accessRig{
		productRig:   newProductRig(),
		t:            t,
		memberships:  &stubMemberships{member: activeMember(), present: true},
		verification: &actorVerification{},
		base:         enterTenant(t, rigTenant),
		tenantPath:   rigTenant,
	}
	r.verification.state = authn.SignupVerified
	r.p.memberships = r.memberships
	r.p.verification = r.verification
	return r
}

func (r *accessRig) next(c *gin.Context) {
	r.reached++
	r.seen, _ = callerFrom(c.Request.Context())
	r.seenCredential, r.hadCredential = scopedCredentialFrom(c.Request.Context())
	c.String(http.StatusOK, "reached")
}

func (r *accessRig) as(opts ...authntest.Option) context.Context {
	r.t.Helper()
	return authntest.Context(r.t, r.base, opts...)
}

func (r *accessRig) anonymous() context.Context {
	r.t.Helper()
	return authntest.Anonymous(r.t, r.base, authn.AccessOptional)
}

func (r *accessRig) dispatch(ctx context.Context, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	r.t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/credentials/c1", nil)
	c.Params = gin.Params{{Key: tenantParam, Value: r.tenantPath}, {Key: credentialParam, Value: "c1"}}
	withRealm("api", handler)(c)
	return w
}

func (r *accessRig) serve(ctx context.Context, g group, write bool) *httptest.ResponseRecorder {
	r.t.Helper()
	return r.dispatch(ctx, r.p.guardRoute(g, write, r.next))
}

func (r *accessRig) serveCredential(ctx context.Context, g group, write bool) *httptest.ResponseRecorder {
	r.t.Helper()
	return r.dispatch(ctx, r.p.guardCredentialRoute(g, write, r.next))
}

// wantRefused fails the test unless w carries status and the problem type typ
// and next was not reached.
func (r *accessRig) wantRefused(w *httptest.ResponseRecorder, status int, typ string) {
	r.t.Helper()
	if w.Code != status {
		r.t.Fatalf("status = %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if got := problemType(r.t, w); got != typ {
		r.t.Errorf("problem type = %q, want %q", got, typ)
	}
	if r.reached != 0 {
		r.t.Errorf("the handler was reached %d time(s), want none", r.reached)
	}
}

// wantReached fails the test unless next was reached once and answered.
func (r *accessRig) wantReached(w *httptest.ResponseRecorder) {
	r.t.Helper()
	if w.Code != http.StatusOK || r.reached != 1 {
		r.t.Fatalf("status = %d with the handler reached %d time(s), want 200 and once: %s",
			w.Code, r.reached, w.Body.String())
	}
}

func problemType(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding the problem %q: %v", w.Body.String(), err)
	}
	return body.Type
}

func impersonating() []authntest.Option {
	return []authntest.Option{
		authntest.WithAccount(memberAccount),
		authntest.WithActor(operatorAccount),
		authntest.WithSession("session-1"),
		authntest.WithScope(rigTenant),
	}
}

func serviceIdentities() map[string][]authntest.Option {
	return map[string][]authntest.Option{
		"a service account":   {authntest.WithMethods(authn.MethodClientSecret)},
		"a workload identity": {authntest.WithMethods(authn.MethodWorkload)},
		"a static subject":    {authntest.WithAccount(authn.StaticPrefix + "ops"), authntest.WithBackend("static")},
	}
}

type routeKind struct {
	name  string
	group group
	write bool
}

func groupName(g group) string {
	if g == selfGroup {
		return "the self-service group"
	}
	return "the tenant group"
}

func describe(g group, write bool) string {
	for _, route := range everyRouteKind {
		if route.group == g && route.write == write {
			return route.name
		}
	}
	return "an unknown route"
}

var everyRouteKind = []routeKind{
	{"a tenant read", tenantGroup, false},
	{"a tenant write", tenantGroup, true},
	{"a self-service read", selfGroup, false},
	{"a self-service write", selfGroup, true},
}

// TestPipelineOrder checks that when two checks would both refuse a request,
// the earlier one in the fixed order answers and the later one is never
// consulted.
func TestPipelineOrder(t *testing.T) {
	t.Run("no identity answers before the membership", func(t *testing.T) {
		r := newAccessRig(t)
		r.memberships.answer(authn.Membership{}, false, nil)
		r.wantRefused(r.serve(r.anonymous(), selfGroup, true), http.StatusUnauthorized, "about:blank")
		if got := r.memberships.asked(); len(got) != 0 {
			t.Errorf("the membership was asked %v, want never", got)
		}
	})

	t.Run("a non-user caller answers before the membership", func(t *testing.T) {
		r := newAccessRig(t)
		r.memberships.answer(authn.Membership{}, false, nil)
		w := r.serve(r.as(authntest.WithMethods(authn.MethodClientSecret)), selfGroup, true)
		r.wantRefused(w, http.StatusForbidden, typeUserRequired)
		if got := r.memberships.asked(); len(got) != 0 {
			t.Errorf("the membership was asked %v, want never", got)
		}
	})

	t.Run("the membership answers before the impersonation", func(t *testing.T) {
		r := newAccessRig(t)
		r.memberships.answer(authn.Membership{}, false, nil)
		r.wantRefused(r.serve(r.as(impersonating()...), selfGroup, true), http.StatusNotFound, typeNotFound)
	})

	t.Run("the impersonation answers before the signup verification", func(t *testing.T) {
		r := newAccessRig(t)
		r.verification.answer(authn.SignupPending, nil)
		w := r.serve(r.as(impersonating()...), selfGroup, true)
		r.wantRefused(w, http.StatusForbidden, authn.ImpersonationRestrictedProblemType)
		if got := r.verification.readFor(); len(got) != 0 {
			t.Errorf("the signup state was read for %v, want never", got)
		}
	})

	t.Run("the signup verification answers before the permission", func(t *testing.T) {
		r := newAccessRig(t)
		r.verification.answer(authn.SignupPending, nil)
		r.guard.setAllow(false)
		r.wantRefused(r.serve(r.as(), tenantGroup, true), http.StatusForbidden, authn.ContactRequiredProblemType)
		if asked, _ := r.guard.decisions(); len(asked) != 0 {
			t.Errorf("the guard was asked %v, want never", asked)
		}
	})

	t.Run("the permission answers before the scope", func(t *testing.T) {
		r := newAccessRig(t)
		r.guard.setAllow(false)
		r.credentials.result = credential.Credential{ID: "c1", Owner: credential.Owner{User: string(otherAccount)}}
		r.wantRefused(r.serveCredential(r.as(), tenantGroup, false), http.StatusForbidden, "about:blank")
		if got := r.credentials.recorded(); len(got) != 0 {
			t.Errorf("the credentials were called %+v, want never", got)
		}
	})
}

// TestNoIdentityIs401 checks that a request without an identity is a 401 with
// the endpoint's challenge on every kind of route, before any check reads
// anything.
func TestNoIdentityIs401(t *testing.T) {
	for _, route := range everyRouteKind {
		t.Run(route.name, func(t *testing.T) {
			r := newAccessRig(t)
			w := r.serve(r.anonymous(), route.group, route.write)
			r.wantRefused(w, http.StatusUnauthorized, "about:blank")
			if got, want := w.Header().Get("WWW-Authenticate"), `Bearer realm="api", Cookie realm="api"`; got != want {
				t.Errorf("WWW-Authenticate = %q, want %q", got, want)
			}
			asked, _ := r.guard.decisions()
			if len(asked) != 0 || len(r.memberships.asked()) != 0 || len(r.verification.readFor()) != 0 {
				t.Errorf("a check was consulted without an identity: guard %v, memberships %v, signup %v",
					asked, r.memberships.asked(), r.verification.readFor())
			}
		})
	}
}

// TestSelfServiceRequiresUserAccount checks that a service account, a workload
// identity and a static subject are refused with user-required on the
// self-service group's reads and writes.
func TestSelfServiceRequiresUserAccount(t *testing.T) {
	for name, opts := range serviceIdentities() {
		for _, write := range []bool{false, true} {
			t.Run(name+" on "+describe(selfGroup, write), func(t *testing.T) {
				r := newAccessRig(t)
				r.wantRefused(r.serve(r.as(opts...), selfGroup, write), http.StatusForbidden, typeUserRequired)
				if got := r.memberships.asked(); len(got) != 0 {
					t.Errorf("the membership was asked %v, want never", got)
				}
			})
		}
	}
}

// TestSelfServiceRequiresMembership checks that the self-service group lets
// through an active member of the resolved tenant only: a missing or suspended
// membership is a 404 not-found and an unreadable one a 503.
func TestSelfServiceRequiresMembership(t *testing.T) {
	t.Run("an active member", func(t *testing.T) {
		r := newAccessRig(t)
		r.wantReached(r.serve(r.as(), selfGroup, true))
		if got, want := r.memberships.asked(), []membershipQuestion{{rigTenant, memberAccount}}; !slices.Equal(got, want) {
			t.Errorf("the membership was asked %v, want %v", got, want)
		}
		if r.seen.group != selfGroup || r.seen.account() != memberAccount {
			t.Errorf("the handler saw the caller %v in group %d, want %s in the self-service group",
				r.seen.account(), r.seen.group, memberAccount)
		}
	})

	t.Run("no membership", func(t *testing.T) {
		r := newAccessRig(t)
		r.memberships.answer(authn.Membership{}, false, nil)
		r.wantRefused(r.serve(r.as(), selfGroup, false), http.StatusNotFound, typeNotFound)
	})

	t.Run("a suspended membership", func(t *testing.T) {
		r := newAccessRig(t)
		suspended := activeMember()
		suspended.Active = false
		r.memberships.answer(suspended, true, nil)
		r.wantRefused(r.serve(r.as(), selfGroup, false), http.StatusNotFound, typeNotFound)
	})

	t.Run("an unreadable membership", func(t *testing.T) {
		r := newAccessRig(t)
		r.memberships.answer(authn.Membership{}, false, errors.New("the directory is down"))
		r.wantRefused(r.serve(r.as(), selfGroup, false), http.StatusServiceUnavailable, "about:blank")
		if !strings.Contains(r.logs.String(), "the membership could not be read") {
			t.Errorf("the log does not record the failed read: %s", r.logs.String())
		}
	})
}

// TestOperatorWithoutMembershipSeesNotFound checks that an operator who holds
// tenant access but is no member is a 404 on the self-service group, while an
// operator impersonating a member is held to that member's membership.
func TestOperatorWithoutMembershipSeesNotFound(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run("an operator with tenant access on "+describe(selfGroup, write), func(t *testing.T) {
			r := newAccessRig(t)
			r.memberships.answer(authn.Membership{}, false, nil)
			r.wantRefused(r.serve(r.as(authntest.WithAccount(operatorAccount)), selfGroup, write),
				http.StatusNotFound, typeNotFound)
			if got, want := r.memberships.asked(), []membershipQuestion{{rigTenant, operatorAccount}}; !slices.Equal(got, want) {
				t.Errorf("the membership was asked %v, want %v", got, want)
			}
		})
	}

	t.Run("an operator impersonating a member", func(t *testing.T) {
		r := newAccessRig(t)
		r.wantReached(r.serve(r.as(impersonating()...), selfGroup, false))
		if got, want := r.memberships.asked(), []membershipQuestion{{rigTenant, memberAccount}}; !slices.Equal(got, want) {
			t.Errorf("the membership was asked %v, want %v", got, want)
		}
	})
}

// TestImpersonationWriteRefused checks that a self-service write under an
// impersonation is refused with the impersonation-restricted type.
func TestImpersonationWriteRefused(t *testing.T) {
	r := newAccessRig(t)
	w := r.serveCredential(r.as(impersonating()...), selfGroup, true)
	r.wantRefused(w, http.StatusForbidden, authn.ImpersonationRestrictedProblemType)
	if got := r.credentials.recorded(); len(got) != 0 {
		t.Errorf("the credentials were called %+v, want never", got)
	}
}

// TestImpersonationReadAllowed checks that a self-service read under an
// impersonation passes as the impersonated member and reads no signup state.
func TestImpersonationReadAllowed(t *testing.T) {
	r := newAccessRig(t)
	r.verification.answer(authn.SignupPending, nil)
	r.wantReached(r.serve(r.as(impersonating()...), selfGroup, false))
	if r.seen.account() != memberAccount {
		t.Errorf("the handler saw the caller %q, want the impersonated %q", r.seen.account(), memberAccount)
	}
	if got := r.verification.readFor(); len(got) != 0 {
		t.Errorf("the signup state was read for %v on a read, want never", got)
	}
}

// TestTenantGroupImpersonatedWriteNotRefusedHere checks that a tenant-group
// write under an impersonation is not refused for the impersonation and is
// verified and authorized as usual, with the actor's signup state read.
func TestTenantGroupImpersonatedWriteNotRefusedHere(t *testing.T) {
	r := newAccessRig(t)
	r.wantReached(r.serve(r.as(impersonating()...), tenantGroup, true))
	if got := r.verification.readFor(); !slices.Equal(got, []authn.AccountID{operatorAccount}) {
		t.Errorf("the signup state was read for %v, want the actor %s", got, operatorAccount)
	}
	if asked, _ := r.guard.decisions(); !slices.Equal(asked, []authz.Permission{PermissionManage}) {
		t.Errorf("the guard was asked %v, want %s", asked, PermissionManage)
	}
}

// TestContactRequired checks that a write by an actor whose signup is pending
// is a 403 contact-required in both groups, an unreadable state a 503, and that
// a read does not consult the state.
func TestContactRequired(t *testing.T) {
	for _, g := range []group{tenantGroup, selfGroup} {
		t.Run("a pending write in "+groupName(g), func(t *testing.T) {
			r := newAccessRig(t)
			r.verification.answer(authn.SignupPending, nil)
			r.wantRefused(r.serve(r.as(), g, true), http.StatusForbidden, authn.ContactRequiredProblemType)
			if got := r.verification.readFor(); !slices.Equal(got, []authn.AccountID{memberAccount}) {
				t.Errorf("the signup state was read for %v, want %s", got, memberAccount)
			}
		})

		t.Run("a pending read in "+groupName(g), func(t *testing.T) {
			r := newAccessRig(t)
			r.verification.answer(authn.SignupPending, nil)
			r.wantReached(r.serve(r.as(), g, false))
			if got := r.verification.readFor(); len(got) != 0 {
				t.Errorf("the signup state was read for %v on a read, want never", got)
			}
		})

		t.Run("an unreadable state in "+groupName(g), func(t *testing.T) {
			r := newAccessRig(t)
			r.verification.answer(authn.SignupNone, errors.New("the account store is down"))
			r.wantRefused(r.serve(r.as(), g, true), http.StatusServiceUnavailable, "about:blank")
			if !strings.Contains(r.logs.String(), "the signup state could not be read") {
				t.Errorf("the log does not record the failed read: %s", r.logs.String())
			}
		})

		t.Run("a verified write in "+groupName(g), func(t *testing.T) {
			r := newAccessRig(t)
			r.wantReached(r.serve(r.as(), g, true))
		})
	}
}

// TestContactRequiredExemptions checks that a write by a service account, a
// workload identity, a static subject, an account the directory does not know
// or an account with no email address passes the signup verification.
func TestContactRequiredExemptions(t *testing.T) {
	for name, opts := range serviceIdentities() {
		t.Run(name, func(t *testing.T) {
			r := newAccessRig(t)
			r.verification.answer(authn.SignupPending, errors.New("the account store is down"))
			r.wantReached(r.serve(r.as(opts...), tenantGroup, true))
			if got := r.verification.readFor(); len(got) != 0 {
				t.Errorf("the signup state was read for %v, want never", got)
			}
		})
	}

	t.Run("an account the directory does not know", func(t *testing.T) {
		r := newAccessRig(t)
		r.verification.answer(authn.SignupNone, authn.ErrAccountNotFound)
		r.wantReached(r.serve(r.as(), tenantGroup, true))
	})

	t.Run("an account with no email address", func(t *testing.T) {
		r := newAccessRig(t)
		r.verification.answer(authn.SignupNone, nil)
		r.wantReached(r.serve(r.as(), selfGroup, true))
	})
}

// TestTenantGroupGuard checks that the tenant group asks the guard once, in the
// domain of the path's tenant, for the read or manage permission by route, and
// that the guard's refusal stands.
func TestTenantGroupGuard(t *testing.T) {
	for _, c := range []struct {
		name  string
		write bool
		want  authz.Permission
	}{
		{"a read", false, PermissionRead},
		{"a write", true, PermissionManage},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newAccessRig(t)
			r.tenantPath = "globex"
			r.wantReached(r.serve(r.as(), tenantGroup, c.write))
			asked, domains := r.guard.decisions()
			if !slices.Equal(asked, []authz.Permission{c.want}) || !slices.Equal(domains, []authz.Domain{"globex"}) {
				t.Errorf("the guard was asked %v in %v, want %s in globex", asked, domains, c.want)
			}
			if r.seen.group != tenantGroup {
				t.Errorf("the handler saw the group %d, want the tenant group", r.seen.group)
			}
		})
	}

	t.Run("a refusal", func(t *testing.T) {
		r := newAccessRig(t)
		r.guard.setAllow(false)
		r.wantRefused(r.serve(r.as(), tenantGroup, false), http.StatusForbidden, "about:blank")
	})
}

// TestSelfGroupNeverAsksGuard checks that the self-service group lets a member
// through without consulting the guard, even one that would refuse.
func TestSelfGroupNeverAsksGuard(t *testing.T) {
	for _, write := range []bool{false, true} {
		r := newAccessRig(t)
		r.guard.setAllow(false)
		r.wantReached(r.serve(r.as(), selfGroup, write))
		if asked, _ := r.guard.decisions(); len(asked) != 0 {
			t.Errorf("the guard was asked %v, want never", asked)
		}
	}
}
