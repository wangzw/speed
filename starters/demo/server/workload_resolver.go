package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

const demoWorkloadModuleName = "demo.workload"

const demoWorkloadBindingsItem = "bindings"

// workloadAttributeKey matches the attribute keys a workload session carries,
// written without the authn.workload. prefix. pkg/authn checks the same pattern
// after prefixing, but its checker is internal to that package, so the host
// states the pattern itself.
var workloadAttributeKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// demoWorkloadBinding is one rule that maps a verified identity token to a
// service account: the issuer it is trusted for, the claims a token must carry,
// the service account it names and the claims bound to the access as
// attributes.
type demoWorkloadBinding struct {
	Issuer     string            `config:"issuer"`
	Claims     map[string]string `config:"claims"`
	Account    string            `config:"account"`
	Attributes map[string]string `config:"attributes"`
}

type demoWorkloadConfig struct {
	Bindings []demoWorkloadBinding `config:"bindings"`
}

func demoWorkloadSchema() config.Schema {
	return config.Schema{
		Namespace: demoWorkloadModuleName,
		Mounts:    []config.Mount{{Value: &demoWorkloadConfig{}}},
		Items: map[string]config.Item{
			demoWorkloadBindingsItem: {
				Origins: config.OriginPrimary,
				Description: "the rules that map a verified workload identity token to a service account; " +
					"the first matching rule answers, and an empty list refuses every exchange",
			},
		},
	}
}

func init() { core.ProcessRegistry.Register(demoWorkloadModule()) }

func demoWorkloadModule() core.Module {
	return core.Module{
		Name: demoWorkloadModuleName,
		Provides: []core.Provision{
			{Token: (*authn.WorkloadResolver)(nil), Exclusive: true},
		},
		Resources: []any{demoWorkloadSchema()},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := core.Resolve[config.Reader](reg)
			if err != nil {
				return core.Enablement{}, fmt.Errorf("%s: reading the bindings from configuration, and no "+
					"reader was handed to the registry before the assembly began: %w", demoWorkloadModuleName, err)
			}
			if _, err = readDemoWorkloadConfig(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newDemoWorkloadResolver(reg)
		},
	}
}

func readDemoWorkloadConfig(reader config.Reader) (demoWorkloadConfig, error) {
	var cfg demoWorkloadConfig
	if err := reader.Decode(demoWorkloadModuleName, &cfg); err != nil {
		return demoWorkloadConfig{}, err
	}
	if err := checkDemoWorkloadBindings(cfg.Bindings); err != nil {
		return demoWorkloadConfig{}, err
	}
	return cfg, nil
}

// registeredWorkloadClaims are the JWT registered claim names; a binding naming only these matches
// every token its issuer signs.
var registeredWorkloadClaims = map[string]bool{
	"iss": true,
	"aud": true,
	"exp": true,
	"iat": true,
	"nbf": true,
	"jti": true,
}

func claimsAreAllRegistered(claims map[string]string) bool {
	for name := range claims {
		if !registeredWorkloadClaims[name] {
			return false
		}
	}
	return true
}

func checkDemoWorkloadBindings(bindings []demoWorkloadBinding) error {
	for i, binding := range bindings {
		path := fmt.Sprintf("%s.%s[%d]", demoWorkloadModuleName, demoWorkloadBindingsItem, i)
		switch {
		case binding.Issuer == "":
			return fmt.Errorf("%s: %s.issuer is empty", demoWorkloadModuleName, path)
		case len(binding.Claims) == 0:
			return fmt.Errorf("%s: %s.claims is empty, so the binding would match every token the issuer signs",
				demoWorkloadModuleName, path)
		case claimsAreAllRegistered(binding.Claims):
			return fmt.Errorf("%s: %s.claims names only registered claims, which every token carries, "+
				"so the binding would match every token the issuer signs", demoWorkloadModuleName, path)
		case binding.Account == "":
			return fmt.Errorf("%s: %s.account is empty", demoWorkloadModuleName, path)
		}
		if _, err := authn.ParseAccountID(binding.Account); err != nil {
			return fmt.Errorf("%s: %s.account is not shaped as an account identifier",
				demoWorkloadModuleName, path)
		}
		if len(binding.Attributes) > authn.SessionWorkloadAttributesMax {
			return fmt.Errorf("%s: %s.attributes names %d entries, more than the %d a workload session holds",
				demoWorkloadModuleName, path, len(binding.Attributes), authn.SessionWorkloadAttributesMax)
		}
		for key := range binding.Attributes {
			if !workloadAttributeKey.MatchString(key) {
				return fmt.Errorf("%s: %s.attributes[%s] is not a key a workload attribute may carry: it must "+
					"match %s", demoWorkloadModuleName, path, key, workloadAttributeKey)
			}
			if len(authn.ReservedPrefixWorkload+key) > authn.SessionWorkloadKeyMax {
				return fmt.Errorf("%s: %s.attributes[%s] is longer than the %d bytes a workload key may carry "+
					"once prefixed with %q", demoWorkloadModuleName, path, key, authn.SessionWorkloadKeyMax,
					authn.ReservedPrefixWorkload)
			}
		}
	}
	return nil
}

type demoWorkloadResolver struct {
	bindings []demoWorkloadBinding
}

var _ authn.WorkloadResolver = (*demoWorkloadResolver)(nil)

func newDemoWorkloadResolver(reg *core.Registry) (*demoWorkloadResolver, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: reading the bindings from configuration: %w", demoWorkloadModuleName, err)
	}
	cfg, err := readDemoWorkloadConfig(reader)
	if err != nil {
		return nil, err
	}
	return &demoWorkloadResolver{bindings: cfg.Bindings}, nil
}

// Resolve returns the grant for the first binding the workload's issuer and
// claims match: the service account identifier the binding names and the bound
// attributes, with no tenant. authn.workload checks the account and its owning
// tenant.
func (r *demoWorkloadResolver) Resolve(_ context.Context, workload authn.Workload) (authn.WorkloadGrant, error) {
	for _, binding := range r.bindings {
		if !binding.matches(workload) {
			continue
		}
		return binding.grant(workload)
	}
	return authn.WorkloadGrant{}, fmt.Errorf("%w: no binding matches the identity token",
		authn.ErrWorkloadRejected)
}

func (b demoWorkloadBinding) matches(workload authn.Workload) bool {
	if workload.Issuer != b.Issuer {
		return false
	}
	for name, want := range b.Claims {
		raw, ok := workload.Claims[name]
		if !ok {
			return false
		}
		value, ok := raw.(string)
		if !ok || value != want {
			return false
		}
	}
	return true
}

func (b demoWorkloadBinding) grant(workload authn.Workload) (authn.WorkloadGrant, error) {
	attributes := make(map[string]string, len(b.Attributes))
	for key, claimName := range b.Attributes {
		raw, ok := workload.Claims[claimName]
		if !ok {
			return authn.WorkloadGrant{}, fmt.Errorf("%w: the identity token carries no %q claim the binding "+
				"names for attribute %q", authn.ErrWorkloadRejected, claimName, key)
		}
		value, ok := raw.(string)
		if !ok {
			return authn.WorkloadGrant{}, fmt.Errorf("%w: the %q claim the binding names for attribute %q is "+
				"not a string", authn.ErrWorkloadRejected, claimName, key)
		}
		if len(value) > authn.SessionWorkloadValueMax {
			return authn.WorkloadGrant{}, fmt.Errorf("%w: the %q claim is longer than the %d bytes an "+
				"attribute value may carry", authn.ErrWorkloadRejected, claimName, authn.SessionWorkloadValueMax)
		}
		if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return authn.WorkloadGrant{}, fmt.Errorf("%w: the %q claim is not plain text an attribute "+
				"value may carry", authn.ErrWorkloadRejected, claimName)
		}
		attributes[key] = value
	}

	return authn.WorkloadGrant{Account: authn.AccountID(b.Account), Attributes: attributes}, nil
}
