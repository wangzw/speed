package resolve

import (
	"fmt"
	"log/slog"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

// fakeRouter stands in for the entry point's router in a unit test: it knows a fixed set of
// endpoint names and hands back an endpoint that records nothing.
type fakeRouter struct{ names []string }

func (f fakeRouter) Endpoint(name string) (speedhttp.Endpoint, error) {
	for _, n := range f.names {
		if n == name {
			return fakeEndpoint{}, nil
		}
	}
	return nil, fmt.Errorf("no endpoint %q", name)
}

func (f fakeRouter) Endpoints() []string { return append([]string(nil), f.names...) }

type fakeEndpoint struct{}

func (fakeEndpoint) Route(string, string, ...gin.HandlerFunc) {}
func (fakeEndpoint) Use(speedhttp.Middleware)                 {}
func (fakeEndpoint) Accepting() bool                          { return true }

// gatedRouter hands back an endpoint whose Use blocks until release is closed,
// so a test can hold Init just before it records the guarded endpoints.
type gatedRouter struct {
	release  <-chan struct{}
	inUse    chan<- struct{}
	endpoint string
}

func (g gatedRouter) Endpoint(name string) (speedhttp.Endpoint, error) {
	if name != g.endpoint {
		return nil, fmt.Errorf("no endpoint %q", name)
	}
	return gatedEndpoint{release: g.release, inUse: g.inUse}, nil
}

func (g gatedRouter) Endpoints() []string { return []string{g.endpoint} }

type gatedEndpoint struct {
	release <-chan struct{}
	inUse   chan<- struct{}
}

func (g gatedEndpoint) Route(string, string, ...gin.HandlerFunc) {}
func (g gatedEndpoint) Use(speedhttp.Middleware) {
	g.inUse <- struct{}{}
	<-g.release
}
func (gatedEndpoint) Accepting() bool { return true }

func routerRegistry(t *testing.T, names ...string) *core.Registry {
	t.Helper()
	reg := core.New()
	reg.Register(core.Module{
		Name:     "stand-in.router",
		Provides: []core.Provision{{Token: (*speedhttp.Router)(nil)}},
	})
	reg.Supply(fakeRouter{names: names}, "stand-in.router")
	return reg
}

// TestTheModuleDeclaresEndpointTenancyExclusively checks that the module claims the capability in
// Provides and claims it exclusively, alongside the Addresser it is delivered with.
func TestTheModuleDeclaresEndpointTenancyExclusively(t *testing.T) {
	var tenancy, addresser *core.Provision
	provided := Module().Provides
	for i := range provided {
		switch provided[i].Token {
		case core.Token((*tenant.EndpointTenancy)(nil)):
			tenancy = &provided[i]
		case core.Token((*tenant.Addresser)(nil)):
			addresser = &provided[i]
		}
	}
	if tenancy == nil {
		t.Fatal("the module does not declare tenant.EndpointTenancy")
	}
	if !tenancy.Exclusive {
		t.Fatal("tenant.EndpointTenancy is declared without Exclusive")
	}
	if addresser == nil || !addresser.Exclusive {
		t.Fatalf("tenant.Addresser is declared as %+v, want it exclusive beside the endpoint question", addresser)
	}
}

// TestResolvesTenantAnswersForTheConfiguredGuardedEndpoints checks that the answer is false before
// Init, that Init records every configured endpoint, and that an endpoint outside the list stays
// false. The configured list has several entries, which one endpoint's registration must not
// shorten or extend.
func TestResolvesTenantAnswersForTheConfiguredGuardedEndpoints(t *testing.T) {
	guarded := []string{"api", "admin"}
	r := newResolver(settings{
		endpoints: guarded,
		extractor: HeaderExtractor,
		header:    "X-Tenant",
	}, nil)
	r.logger = slog.New(slog.DiscardHandler)

	for _, endpoint := range guarded {
		if r.ResolvesTenant(endpoint) {
			t.Fatalf("ResolvesTenant(%q) is true before Init recorded the endpoint", endpoint)
		}
	}

	r.open()
	if err := r.wire(routerRegistry(t, append(guarded, "login")...)); err != nil {
		t.Fatalf("Init over a router that declares the guarded endpoints: %v", err)
	}

	for _, endpoint := range guarded {
		if !r.ResolvesTenant(endpoint) {
			t.Fatalf("ResolvesTenant(%q) is false after Init, want the configured endpoint true", endpoint)
		}
	}
	if r.ResolvesTenant("login") {
		t.Fatal("ResolvesTenant(\"login\") is true, want an endpoint outside the list false")
	}
	if r.ResolvesTenant("") {
		t.Fatal("ResolvesTenant(\"\") is true, want an empty name false")
	}
}

// TestResolvesTenantIsSafeWhileInitRecordsEndpoints checks that a query and Init's recording may
// run at the same time, which the race detector judges, and that the endpoint is true once Init
// has returned. Init is held just before it records the guarded endpoints; the queries enter
// ResolvesTenant before that point and continue after Init is released, so the reads and the
// write overlap without an ordering edge between them.
func TestResolvesTenantIsSafeWhileInitRecordsEndpoints(t *testing.T) {
	r := newResolver(settings{
		endpoints: []string{"api"},
		extractor: HeaderExtractor,
		header:    "X-Tenant",
	}, nil)
	r.logger = slog.New(slog.DiscardHandler)
	r.open()

	release := make(chan struct{})
	inUse := make(chan struct{}, 1)
	reg := core.New()
	reg.Register(core.Module{
		Name:     "stand-in.router",
		Provides: []core.Provision{{Token: (*speedhttp.Router)(nil)}},
	})
	reg.Supply(gatedRouter{release: release, inUse: inUse, endpoint: "api"}, "stand-in.router")

	var recording sync.WaitGroup
	recording.Add(1)
	go func() {
		defer recording.Done()
		if err := r.wire(reg); err != nil {
			t.Errorf("Init over the router: %v", err)
		}
	}()

	started := make(chan bool, 8)
	var querying sync.WaitGroup
	for range 8 {
		querying.Add(1)
		go func() {
			defer querying.Done()
			started <- r.ResolvesTenant("api")
			<-release
			for range 200 {
				_ = r.ResolvesTenant("api")
			}
		}()
	}
	<-inUse
	if r.ResolvesTenant("api") {
		t.Error("ResolvesTenant(\"api\") is true before Init recorded the endpoint")
	}
	for range 8 {
		if <-started {
			t.Error("ResolvesTenant(\"api\") was true before Init recorded the endpoint")
		}
	}
	close(release)
	querying.Wait()
	recording.Wait()
	if !r.ResolvesTenant("api") {
		t.Fatal("ResolvesTenant(\"api\") is false after Init returned")
	}
}

// TestTheModuleDeliversEndpointTenancyInAnAssembly checks that a real assembly resolves the
// capability to this module's own answer, guarding the configured endpoint and no other.
func TestTheModuleDeliversEndpointTenancyInAnAssembly(t *testing.T) {
	var delivered tenant.EndpointTenancy
	register := func(reg *core.Registry, _ speedhttp.Endpoint) error {
		tenancy, err := core.Resolve[tenant.EndpointTenancy](reg)
		if err != nil {
			return err
		}
		delivered = tenancy
		return nil
	}

	startHost(t, hostOptions{roster: standardRoster(), register: register})
	if delivered == nil {
		t.Fatal("the assembly resolved no EndpointTenancy")
	}
	if !delivered.ResolvesTenant(guardedEndpoint) {
		t.Fatalf("ResolvesTenant(%q) is false in an assembly that guards it", guardedEndpoint)
	}
	if delivered.ResolvesTenant("login") {
		t.Fatal("ResolvesTenant(\"login\") is true, want an endpoint outside tenant.resolve.endpoints false")
	}
}
