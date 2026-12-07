package guard_test

import (
	"context"
	"errors"
	"log/slog"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/admission"
	"github.com/vislake/speed/pkg/tenant/resolve"
)

const (
	conflictPath   = "/x"
	conflictMethod = nethttp.MethodPost
)

// declaration is one module's declaration for POST /x: open, or requiring perm.
type declaration struct {
	name     string
	endpoint string
	open     bool
	perm     authz.Permission
}

// declaringModule mounts POST /x on one endpoint and declares it. Its Name
// decides when its Init runs among the other declarers (Kahn order takes the
// smallest ready name).
func declaringModule(d declaration) core.Module {
	return core.Module{
		Name: d.name,
		Requires: []core.Requirement{
			{Token: (*speedhttp.Router)(nil)},
			{Token: (*authz.Gate)(nil)},
		},
		New: func(context.Context, *core.Registry) (any, error) { return struct{}{}, nil },
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			declarations, err := core.Resolve[authz.Gate](reg)
			if err != nil {
				return err
			}
			ep, err := router.Endpoint(d.endpoint)
			if err != nil {
				return err
			}
			ep.Route(conflictMethod, conflictPath, func(c *gin.Context) {
				c.String(nethttp.StatusOK, "reached")
			})
			if d.open {
				declarations.Open(conflictMethod, conflictPath)
			} else {
				declarations.Require(conflictMethod, conflictPath, d.perm)
			}
			return nil
		},
	}
}

// runDeclarers runs the live assembly with the given declarers in place of the
// fixed registrant. It reports whether the assembly reached Serve and the
// error Run ended with when it did not.
func runDeclarers(t *testing.T, declarers []core.Module) (served bool, err error) {
	t.Helper()
	gin.SetMode(gin.ReleaseMode)

	c := chain{}
	entry := speedhttp.Module()
	gateway := gate.Module()
	resolver := resolve.Module()
	admitter := admission.Module()
	guardMod := guard.Module()
	reader := authntest.ConfigReaderAll(t, c.body(), entry, gateway, resolver, admitter, guardMod)

	logs := newRecorder()
	servedCh := make(chan struct{})
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(entry)
	reg.Register(gateway)
	reg.Register(resolver)
	reg.Register(admitter)
	reg.Register(guardMod)
	reg.Register(provide("stand-in.backend", (*authn.Verifier)(nil), credentials{}))
	reg.Register(provide("stand-in.roster", (*tenant.Catalog)(nil), roster{}))
	reg.Register(provide("stand-in.members", (*authn.Memberships)(nil), memberships{}))
	reg.Register(provide("stand-in.enforcer", (*authz.Enforcer)(nil), authztest.NewEnforcer()))
	reg.Register(provide("stand-in.catalog", (*authz.Catalog)(nil),
		authztest.NewCatalog(authz.PermissionAccountRead, authz.PermissionAccountCreate)))
	reg.Register(provide("stand-in.logger", (*log.Logger)(nil), namedLogger{logger: slog.New(logs)}))
	for _, d := range declarers {
		reg.Register(d)
	}
	reg.Register(serveSignal(servedCh))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runErr = reg.Run(ctx)
	}()

	limit := waitLimit()
	select {
	case <-done:
		return false, runErr
	case <-servedCh:
	case <-time.After(limit):
		cancel()
		t.Fatalf("the assembly did not start within %s", limit)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("the assembly did not stop within %s", limit)
	}
	if runErr != nil {
		t.Fatalf("the assembly served but ended with %v", runErr)
	}
	return true, nil
}

func serveSignal(served chan<- struct{}) core.Module {
	return core.Module{
		Name: "stand-in.signal",
		Serve: func(context.Context, *core.Registry, any) error {
			close(served)
			return nil
		},
	}
}

// assertStartupRefused checks that the assembly did not serve and that the
// startup error names every want.
func assertStartupRefused(t *testing.T, served bool, err error, want ...string) {
	t.Helper()
	if served {
		t.Fatal("the assembly served; want the startup refused")
	}
	if !errors.Is(err, authz.ErrUnknownPermission) {
		t.Fatalf("the startup ended with %v, want an error wrapping authz.ErrUnknownPermission", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the startup error %q does not name %q", err, w)
		}
	}
}

// TestADeclarationOnOneEndpointDoesNotSpeakForAnother checks that a declaration
// on one endpoint's route does not change another endpoint's route with the same
// method and path: the conflicting declarations fail the startup in both
// initialisation orders.
func TestADeclarationOnOneEndpointDoesNotSpeakForAnother(t *testing.T) {
	cases := []struct {
		name      string
		declarers []core.Module
	}{
		{
			// aopen < zprotect: Open runs first, Require last.
			name: "require last",
			declarers: []core.Module{
				declaringModule(declaration{"stand-in.aopen", publicEndpoint, true, ""}),
				declaringModule(declaration{"stand-in.zprotect", internalEndpoint, false, authz.PermissionAccountRead}),
			},
		},
		{
			// aprotect < zopen: Require runs first, Open last.
			name: "open last",
			declarers: []core.Module{
				declaringModule(declaration{"stand-in.aprotect", internalEndpoint, false, authz.PermissionAccountRead}),
				declaringModule(declaration{"stand-in.zopen", publicEndpoint, true, ""}),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			served, err := runDeclarers(t, tc.declarers)
			assertStartupRefused(t, served, err,
				conflictMethod, conflictPath, "open", string(authz.PermissionAccountRead))
		})
	}
}

// TestTwoDifferentPermissionsOnOneRouteFailTheStartup checks that one method
// and path declared with two different permissions fails the startup.
func TestTwoDifferentPermissionsOnOneRouteFailTheStartup(t *testing.T) {
	declarers := []core.Module{
		declaringModule(declaration{"stand-in.aread", publicEndpoint, false, authz.PermissionAccountRead}),
		declaringModule(declaration{"stand-in.zcreate", internalEndpoint, false, authz.PermissionAccountCreate}),
	}
	served, err := runDeclarers(t, declarers)
	assertStartupRefused(t, served, err,
		conflictMethod, conflictPath, string(authz.PermissionAccountRead), string(authz.PermissionAccountCreate))
}

// TestAnIdenticalRepeatStarts checks that the same declaration made twice is not
// a conflict and the assembly starts.
func TestAnIdenticalRepeatStarts(t *testing.T) {
	cases := map[string][]core.Module{
		"two opens": {
			declaringModule(declaration{"stand-in.aopen", publicEndpoint, true, ""}),
			declaringModule(declaration{"stand-in.zopen", internalEndpoint, true, ""}),
		},
		"the same permission twice": {
			declaringModule(declaration{"stand-in.aprotect", publicEndpoint, false, authz.PermissionAccountRead}),
			declaringModule(declaration{"stand-in.zprotect", internalEndpoint, false, authz.PermissionAccountRead}),
		},
	}
	for name, declarers := range cases {
		t.Run(name, func(t *testing.T) {
			served, err := runDeclarers(t, declarers)
			if err != nil {
				t.Fatalf("the startup ended with %v, want nil", err)
			}
			if !served {
				t.Fatal("the assembly did not serve; want the identical repeat to start")
			}
		})
	}
}
