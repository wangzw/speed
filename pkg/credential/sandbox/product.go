package sandbox

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// ModuleName is the module's name and its configuration namespace.
	ModuleName = "credential.sandbox"
	// Kind is the carrier kind: a sandbox is the delivery.Environment whose
	// Kind is Kind and whose ID is the sandbox ID.
	Kind = "sandbox"

	serviceName = "credential"
)

// deps are what the module hands newProduct. MountSource empty means no mount
// source is configured.
type deps struct {
	Sandboxes   sbx.Sandboxes
	Deliveries  delivery.Deliveries
	Helpers     delivery.Helpers
	Catalog     tenant.Catalog
	Clock       clock.Clock
	Logger      *slog.Logger
	MountSource string
}

// product is the module's instance: the carrier, the call handler and the
// runner.
type product struct {
	sandboxes   sbx.Sandboxes
	deliveries  delivery.Deliveries
	helpers     delivery.Helpers
	catalog     tenant.Catalog
	clock       clock.Clock
	logger      *slog.Logger
	mountSource string

	// stopping is true once the module's Stop has begun.
	stopping atomic.Bool
	// tenantOf returns the tenant ctx belongs to.
	tenantOf func(context.Context) (tenant.ID, bool)
}

// newProduct builds a product from d, taking the real clock when d.Clock is
// nil and a logger that discards everything when d.Logger is nil.
func newProduct(d deps) *product {
	p := &product{
		sandboxes:   d.Sandboxes,
		deliveries:  d.Deliveries,
		helpers:     d.Helpers,
		catalog:     d.Catalog,
		clock:       d.Clock,
		logger:      d.Logger,
		mountSource: d.MountSource,
		tenantOf:    tenant.FromContext,
	}
	if p.clock == nil {
		p.clock = clock.Real()
	}
	if p.logger == nil {
		p.logger = slog.New(slog.DiscardHandler)
	}
	return p
}

// subPathOf returns the path of ref's directory under the mount source,
// <Tenant>/<Credential>. It answers an error when either is not a single path
// element.
func subPathOf(ref credential.DirRef) (string, error) {
	for _, part := range []struct{ name, value string }{
		{"tenant", ref.Tenant},
		{"credential", ref.Credential},
	} {
		if part.value == "" || part.value == "." || part.value == ".." || strings.Contains(part.value, "/") {
			return "", fmt.Errorf("credential.sandbox: the directory's %s %q is not a single path element", part.name, part.value)
		}
	}
	return ref.Tenant + "/" + ref.Credential, nil
}

// sameTenant answers an error unless ctx belongs to the tenant want.
func (p *product) sameTenant(ctx context.Context, want string) error {
	got, ok := p.tenantOf(ctx)
	if !ok || got == "" {
		return fmt.Errorf("credential.sandbox: the context belongs to no tenant, the directory to tenant %q", want)
	}
	if string(got) != want {
		return fmt.Errorf("credential.sandbox: the context belongs to tenant %q, the directory to tenant %q", got, want)
	}
	return nil
}
