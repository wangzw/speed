// Package serviceaccount declares the authn.serviceaccount module: its routes,
// request bodies, views and generated OpenAPI fragments.
package serviceaccount

import (
	"context"
	_ "embed"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/feature"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// ModuleName is this module's name in the registry, its configuration
// namespace and its static feature name.
const ModuleName = "authn.serviceaccount"

const (
	fragmentTitle   = "authn serviceaccount"
	fragmentVersion = "1.0.0"
)

//go:embed openapi/serviceaccount.json
var platformFragment []byte

//go:embed openapi/serviceaccount.tenants.json
var tenantsFragment []byte

var (
	platformSpec = speedhttp.Spec{
		Endpoint: "admin", Prefix: "api", Version: "v1",
		Scope: speedhttp.ScopeSystem, Document: platformFragment,
	}
	tenantsSpec = speedhttp.Spec{
		Endpoint: "api", Prefix: "api", Version: "v1",
		Scope: speedhttp.ScopeTenants, Document: tenantsFragment,
	}
)

func init() { core.ProcessRegistry.Register(Module()) }

// Module returns the descriptor a host registers. It carries the two route
// specs and the static feature, and Prepare answers enabled.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Resources: []any{
			platformSpec,
			tenantsSpec,
			feature.Spec{Name: ModuleName},
		},
		Prepare: prepare,
	}
}

func prepare(context.Context, *core.Registry) (core.Enablement, error) {
	return core.Enablement{State: core.StateEnabled}, nil
}
