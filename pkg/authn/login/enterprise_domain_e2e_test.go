package login_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/sso"
	"github.com/vislake/speed/pkg/core"
)

// providerIDHolder carries the created provider's identifier to the stand-in
// method, which has no other way to learn it before the flow starts.
type providerIDHolder struct {
	mu sync.Mutex
	id string
}

func (h *providerIDHolder) set(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.id = id
}

func (h *providerIDHolder) get() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.id
}

type malformedDomainMethod struct{ provider *providerIDHolder }

func (malformedDomainMethod) Name() string { return "oidc-malformed-domain" }

func (malformedDomainMethod) Describe() authn.MethodDescriptor {
	return authn.MethodDescriptor{
		Name: "oidc-malformed-domain", Kind: authn.MethodKindEnterprise,
		Protocol: authn.MethodProtocolOIDC, OpensAccount: true,
	}
}

func (m malformedDomainMethod) Begin(context.Context, authn.Start) (authn.Step, error) {
	id := m.provider.get()
	return authn.StepProven(authn.Proof{
		Provider: id,
		External: &authn.External{
			Provider: "oidc:" + id, Subject: "u9", Email: "user@a..example",
		},
		Methods: []authn.Method{authn.MethodOIDC},
	}), nil
}

func (malformedDomainMethod) Answer(context.Context, authn.FlowState, authn.StepInput) (authn.Step, error) {
	return authn.Step{}, fmt.Errorf("the stand-in enterprise method has no answer step")
}

func malformedDomainMethodModule(holder *providerIDHolder) core.Module {
	return core.Module{
		Name:     "stand-in.oidc-malformed-domain",
		Provides: []core.Provision{{Token: (*authn.LoginMethod)(nil)}},
		New: func(context.Context, *core.Registry) (any, error) {
			return malformedDomainMethod{provider: holder}, nil
		},
	}
}

// TestAnEnterpriseLoginWithAnUnnormalizableDomainAnswersLoginFailed checks that
// a declared address whose domain the register cannot normalize answers 401
// login-failed.
func TestAnEnterpriseLoginWithAnUnnormalizableDomainAnswersLoginFailed(t *testing.T) {
	const rootKey = "login-domain-tests-root-key-0123456789"
	holder := &providerIDHolder{}
	var register authn.SSOProviders
	capture := core.Module{
		Name:     "stand-in.sso-capture",
		Requires: []core.Requirement{{Token: (*authn.SSOProviders)(nil)}},
		New: func(_ context.Context, reg *core.Registry) (any, error) {
			providers, err := core.Resolve[authn.SSOProviders](reg)
			register = providers
			return struct{}{}, err
		},
	}
	sections := map[string]any{
		"db": map[string]any{"sqlite": map[string]any{
			"dsn":            filepath.Join(t.TempDir(), "authn.db"),
			"encryption-key": rootKey,
		}},
	}

	assembleWithSections(t, []core.Module{sso.Module(), capture, malformedDomainMethodModule(holder)}, sections,
		func(h *harness) {
			provider, err := register.Put(h.ctx, authn.SSOProvider{
				Tenant:           "acme",
				Protocol:         authn.SSOProtocolOIDC,
				Name:             "malformed",
				Enabled:          true,
				Provisioning:     authn.ProvisioningJIT,
				UsernameStrategy: authn.UsernameStrategyUserConfirm,
				Config:           json.RawMessage(`{"issuer":"https://idp.example.com","client_id":"client-1"}`),
			}, nil)
			if err != nil {
				t.Fatalf("creating the provider: %v", err)
			}
			holder.set(provider.ID)

			start := h.post("/api/v1/auth/flows", map[string]any{
				"method": "oidc-malformed-domain",
				"input":  map[string]string{"provider": provider.ID},
			})
			if start.status != http.StatusUnauthorized ||
				start.json(t)["type"] != "urn:speed:authn:login-failed" {
				t.Fatalf("an enterprise login whose domain cannot normalize answered %d %s, want 401 login-failed",
					start.status, start.body)
			}
		})
}
