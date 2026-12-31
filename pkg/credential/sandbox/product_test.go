package sandbox

import (
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// sentinels are the sentinels an error of the shared helpers must not wrap.
var sentinels = []error{
	credential.ErrUnsupported,
	delivery.ErrInvalidPlan,
	delivery.ErrUnsupported,
	delivery.ErrNotFound,
	delivery.ErrNotRunning,
	delivery.ErrBusy,
	delivery.ErrGone,
	sbx.ErrInvalidRequest,
}

// TestNamesAreStable checks the module name, the carrier kind and the call
// service name, which configuration, stored environments and helper channels
// carry across releases.
func TestNamesAreStable(t *testing.T) {
	if ModuleName != "credential.sandbox" || Kind != "sandbox" || serviceName != "credential" {
		t.Errorf("names = %q, %q, %q, want credential.sandbox, sandbox, credential", ModuleName, Kind, serviceName)
	}
}

// TestNewProductFillsDefaults checks that newProduct takes the real clock, a
// logger that discards everything and the tenant of the context when the
// deps leave them out, and starts not stopping.
func TestNewProductFillsDefaults(t *testing.T) {
	p := newProduct(deps{})
	if p.clock != clock.Real() {
		t.Errorf("clock = %v, want clock.Real()", p.clock)
	}
	if p.logger == nil || p.logger.Handler() != slog.DiscardHandler {
		t.Errorf("logger = %v, want one over slog.DiscardHandler", p.logger)
	}
	if p.tenantOf == nil {
		t.Fatal("tenantOf is nil")
	}
	if _, ok := p.tenantOf(withTestTenant(t.Context(), "t1")); ok {
		t.Error("the default tenantOf reads the test context key, want tenant.FromContext")
	}
	if reflect.ValueOf(p.tenantOf).Pointer() != reflect.ValueOf(tenant.FromContext).Pointer() {
		t.Error("the default tenantOf is not tenant.FromContext")
	}
	if p.stopping.Load() {
		t.Error("a new product is stopping")
	}
	if p.mountSource != "" || p.sandboxes != nil || p.deliveries != nil || p.helpers != nil || p.catalog != nil {
		t.Error("newProduct filled in a dependency the deps left out")
	}
}

// TestNewProductKeepsSuppliedDependencies checks that newProduct keeps every
// dependency and the mount source it is given.
func TestNewProductKeepsSuppliedDependencies(t *testing.T) {
	sandboxes, deliveries, helpers, catalog := &fakeSandboxes{}, &fakeDeliveries{}, &fakeHelpers{}, &fakeCatalog{}
	manual := clocktest.New(testStart)
	logger := (&logRecorder{}).logger()
	p := newProduct(deps{
		Sandboxes:   sandboxes,
		Deliveries:  deliveries,
		Helpers:     helpers,
		Catalog:     catalog,
		Clock:       manual,
		Logger:      logger,
		MountSource: "credential-dirs",
	})
	if p.sandboxes != sandboxes || p.deliveries != deliveries || p.helpers != helpers || p.catalog != catalog {
		t.Error("newProduct did not keep the supplied doubles")
	}
	if p.clock != manual || p.logger != logger || p.mountSource != "credential-dirs" {
		t.Errorf("clock, logger, mount source = %v, %v, %q, want the supplied ones", p.clock, p.logger, p.mountSource)
	}
}

// TestSubPathOf checks the sub path of a directory reference and that a
// tenant or credential that is not a single path element is refused without
// a sentinel.
func TestSubPathOf(t *testing.T) {
	got, err := subPathOf(credential.DirRef{Tenant: "t1", Credential: "c-9", Path: "/srv/dirs/t1/c-9"})
	if err != nil || got != "t1/c-9" {
		t.Errorf("subPathOf = %q, %v, want t1/c-9", got, err)
	}
	for _, bad := range []string{"", ".", "..", "a/b", "/a", "a/"} {
		for _, ref := range []credential.DirRef{
			{Tenant: bad, Credential: "c1"},
			{Tenant: "t1", Credential: bad},
		} {
			got, err := subPathOf(ref)
			if err == nil || got != "" {
				t.Errorf("subPathOf(%+v) = %q, %v, want an error", ref, got, err)
				continue
			}
			for _, s := range sentinels {
				if errors.Is(err, s) {
					t.Errorf("subPathOf(%+v) wraps %v", ref, s)
				}
			}
		}
	}
}

// TestSameTenant checks that sameTenant refuses a context without a tenant or
// with another tenant, naming only the tenants, and accepts the same tenant.
func TestSameTenant(t *testing.T) {
	p := newTestProduct(t).p
	cases := []struct {
		name    string
		ctxID   string
		wantErr bool
	}{
		{"no tenant", "", true},
		{"other tenant", "t2", true},
		{"same tenant", "t1", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			if c.ctxID != "" {
				ctx = withTestTenant(ctx, tenant.ID(c.ctxID))
			}
			err := p.sameTenant(ctx, "t1")
			if !c.wantErr {
				if err != nil {
					t.Fatalf("sameTenant = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("sameTenant = nil, want an error")
			}
			if !strings.Contains(err.Error(), `"t1"`) || (c.ctxID != "" && !strings.Contains(err.Error(), `"t2"`)) {
				t.Errorf("sameTenant = %q, want it to name the tenants", err)
			}
			for _, s := range sentinels {
				if errors.Is(err, s) {
					t.Errorf("sameTenant wraps %v", s)
				}
			}
		})
	}
}
