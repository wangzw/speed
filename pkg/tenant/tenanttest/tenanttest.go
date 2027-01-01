// Package tenanttest puts a tenant into a context for a host's tests, without a roster.
package tenanttest

import (
	"context"
	"testing"

	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/internal/tenantctx"
)

// Enter returns ctx carrying the tenant id as the roster's Enter leaves it: tenant.FromContext
// reads id, the context's logger carries it as tenant_id, and tenant.CrossTenant takes both off.
// It reads no roster, so whether such a tenant exists or is served is not checked. An id outside
// the domain tenant.IsIdentifier admits fails the test through t.Fatalf, returning ctx unchanged.
func Enter(t testing.TB, ctx context.Context, id tenant.ID) context.Context {
	t.Helper()
	if !tenant.IsIdentifier(string(id)) {
		t.Fatalf("tenanttest: %q is not a tenant identifier", id)
		return ctx
	}
	return tenantctx.Bind(ctx, string(id), tenantctx.Logger{With: log.WithAttrs, Without: log.WithoutAttrs})
}
