package admin

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authz"
	speedhttp "github.com/vislake/speed/pkg/http"
)

type route struct {
	declared speedhttp.Declared
	handler  gin.HandlerFunc
}

func routeOf[In, Out any](
	p *product, g group, op speedhttp.Operation[In, Out], handle func(context.Context, In) (Out, error),
) route {
	write := op.Method != http.MethodGet
	handler := op.Handle(handle)
	if strings.Contains(op.Path, "/:"+credentialParam) {
		handler = p.guardCredentialRoute(g, write, handler)
	} else {
		handler = p.guardRoute(g, write, handler)
	}
	return route{declared: op, handler: handler}
}

func (p *product) routes(g group) []route {
	if g == tenantGroup {
		return []route{
			routeOf(p, g, tenantListOperation, listCredentials[tenantInput](p)),
			routeOf(p, g, tenantKindsOperation, listKinds[tenantInput](p)),
			routeOf(p, g, tenantGetOperation, showCredential[tenantCredentialInput]()),
			routeOf(p, g, tenantHoldersOperation, listHolders[tenantCredentialInput](p)),
			routeOf(p, g, tenantCreateOperation, createCredential[tenantCreateInput](p)),
			routeOf(p, g, tenantReplaceOperation, replaceCredential[tenantReplaceInput](p)),
			routeOf(p, g, tenantUpdateOperation, updateCredential[tenantUpdateInput](p)),
			routeOf(p, g, tenantDisableOperation, switchCredential[tenantCredentialInput](p, false)),
			routeOf(p, g, tenantEnableOperation, switchCredential[tenantCredentialInput](p, true)),
			routeOf(p, g, tenantDeleteOperation, deleteCredential[tenantDeleteInput](p)),
			routeOf(p, g, tenantAuthBeginOperation, beginAuthorization[tenantAuthBeginInput](p)),
			routeOf(p, g, tenantAuthCompleteOperation, completeAuthorization[tenantAuthCompleteInput](p)),
			routeOf(p, g, tenantAuthPollOperation, pollAuthorization[tenantAuthInput](p)),
			routeOf(p, g, tenantAuthGetOperation, showAuthorization[tenantAuthInput](p)),
			routeOf(p, g, tenantAuthCancelOperation, cancelAuthorization[tenantAuthInput](p)),
		}
	}
	return []route{
		routeOf(p, g, selfListOperation, listCredentials[struct{}](p)),
		routeOf(p, g, selfKindsOperation, listKinds[struct{}](p)),
		routeOf(p, g, selfGetOperation, showCredential[selfCredentialInput]()),
		routeOf(p, g, selfHoldersOperation, listHolders[selfCredentialInput](p)),
		routeOf(p, g, selfCreateOperation, createCredential[selfCreateInput](p)),
		routeOf(p, g, selfReplaceOperation, replaceCredential[selfReplaceInput](p)),
		routeOf(p, g, selfUpdateOperation, updateCredential[selfUpdateInput](p)),
		routeOf(p, g, selfDisableOperation, switchCredential[selfCredentialInput](p, false)),
		routeOf(p, g, selfEnableOperation, switchCredential[selfCredentialInput](p, true)),
		routeOf(p, g, selfDeleteOperation, deleteCredential[selfDeleteInput](p)),
		routeOf(p, g, selfAuthBeginOperation, beginAuthorization[selfAuthBeginInput](p)),
		routeOf(p, g, selfAuthCompleteOperation, completeAuthorization[selfAuthCompleteInput](p)),
		routeOf(p, g, selfAuthPollOperation, pollAuthorization[selfAuthInput](p)),
		routeOf(p, g, selfAuthGetOperation, showAuthorization[selfAuthInput](p)),
		routeOf(p, g, selfAuthCancelOperation, cancelAuthorization[selfAuthInput](p)),
	}
}

var groups = []group{tenantGroup, selfGroup}

func (p *product) mount(router speedhttp.Router) error {
	if p.routeGuard == nil {
		return fmt.Errorf("%s: the tenant-scoped routes need the tenant administration guard, and no "+
			"module delivers it. Write the tenant resolving module's name into this command", ModuleName)
	}
	type target struct {
		name     string
		endpoint speedhttp.Endpoint
	}
	targets := make([]target, 0, len(p.cfg.endpoints))
	for _, name := range p.cfg.endpoints {
		endpoint, err := router.Endpoint(name)
		if err != nil {
			return fmt.Errorf("%s: %w: %q: %w", ModuleName, authz.ErrUnknownEndpoint, name, err)
		}
		targets = append(targets, target{name: name, endpoint: endpoint})
	}
	for _, tgt := range targets {
		for _, g := range groups {
			for _, r := range p.routes(g) {
				handler := r.handler
				if g == tenantGroup {
					handler = p.routeGuard.GuardTenantAdmin(handler)
				}
				speedhttp.RouteOperation(tgt.endpoint, specOf(g), r.declared, withRealm(tgt.name, handler))
			}
		}
	}
	return nil
}

func (p *product) declareOpen() {
	if p.gate == nil {
		return
	}
	for _, g := range groups {
		for _, r := range p.routes(g) {
			d := r.declared.Descriptor()
			p.gate.Open(d.Method, specOf(g).ResolvePath(d.Path))
		}
	}
}
