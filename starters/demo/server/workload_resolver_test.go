package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

func demoWorkloadWorkload(issuer string, claims map[string]any) authn.Workload {
	return authn.Workload{Issuer: issuer, Subject: "repo:owner/repo", Claims: claims}
}

// TestWorkloadResolverTakesTheFirstMatchingBinding checks that the first binding whose issuer and
// claims match answers its account identifier and bound facts.
func TestWorkloadResolverTakesTheFirstMatchingBinding(t *testing.T) {
	t.Parallel()
	resolver := &demoWorkloadResolver{
		bindings: []demoWorkloadBinding{
			{
				Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"},
				Account: "acct-first", Attributes: map[string]string{"repository": "repository"},
			},
			{
				Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"},
				Account: "acct-second",
			},
		},
	}

	grant, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test",
		map[string]any{"role": "worker", "repository": "example/owner/repo"}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if grant.Account != "acct-first" {
		t.Errorf("Resolve answered account %q, want the first binding's %q", grant.Account, "acct-first")
	}
	if got := grant.Attributes["repository"]; got != "example/owner/repo" {
		t.Errorf("the bound repository is %q, want the first binding's fact", got)
	}
}

// TestWorkloadResolverDoesNotMatchAClaimThatIsAbsentUnequalOrNotAString checks that a claim the
// binding names must be present, equal and a string for the binding to match.
func TestWorkloadResolverDoesNotMatchAClaimThatIsAbsentUnequalOrNotAString(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		binding map[string]string
		claims  map[string]any
	}{
		{"absent", map[string]string{"role": "worker"}, map[string]any{}},
		{"unequal", map[string]string{"role": "worker"}, map[string]any{"role": "human"}},
		{"not a string", map[string]string{"role": "worker"}, map[string]any{"role": 42}},
		{"a boolean where a string is asked", map[string]string{"admin": "true"}, map[string]any{"admin": true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			resolver := &demoWorkloadResolver{
				bindings: []demoWorkloadBinding{
					{Issuer: "https://issuer.test", Claims: c.binding, Account: "acct-service"},
				},
			}
			_, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test", c.claims))
			if !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("Resolve answered %v, want ErrWorkloadRejected", err)
			}
		})
	}
}

// TestWorkloadResolverRejectsATokenFromAnotherIssuer checks that the issuer is compared byte for
// byte, including case, and a token from any other issuer is rejected.
func TestWorkloadResolverRejectsATokenFromAnotherIssuer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		issuer string
	}{
		{"a different issuer", "https://other.test"},
		{"a different case", "https://ISSUER.test"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			resolver := &demoWorkloadResolver{
				bindings: []demoWorkloadBinding{
					{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service"},
				},
			}
			_, err := resolver.Resolve(t.Context(), demoWorkloadWorkload(c.issuer, map[string]any{"role": "worker"}))
			if !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("Resolve answered %v, want ErrWorkloadRejected", err)
			}
		})
	}
}

// TestWorkloadResolverAnswersTheBoundFacts checks that a matching binding answers its account
// identifier and attribute facts, bare and unprefixed.
func TestWorkloadResolverAnswersTheBoundFacts(t *testing.T) {
	t.Parallel()
	resolver := &demoWorkloadResolver{
		bindings: []demoWorkloadBinding{{
			Issuer:     "https://issuer.test",
			Claims:     map[string]string{"role": "worker"},
			Account:    "acct-service",
			Attributes: map[string]string{"repository": "repository", "ref": "ref"},
		}},
	}

	grant, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test", map[string]any{
		"role":       "worker",
		"repository": "example/owner/repo",
		"ref":        "refs/heads/main",
	}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if grant.Account != "acct-service" {
		t.Errorf("the grant names account %q, want %q", grant.Account, "acct-service")
	}
	want := map[string]string{"repository": "example/owner/repo", "ref": "refs/heads/main"}
	for key, value := range want {
		if grant.Attributes[key] != value {
			t.Errorf("attribute %q = %q, want %q", key, grant.Attributes[key], value)
		}
		if _, prefixed := grant.Attributes[authn.ReservedPrefixWorkload+key]; prefixed {
			t.Errorf("attribute %q carries the session prefix; the grant's keys must be bare", key)
		}
	}
}

// TestWorkloadResolverNeedsNeitherAccountsNorTenantDirectory checks that the resolver module
// requires neither capability and builds from configuration alone.
func TestWorkloadResolverNeedsNeitherAccountsNorTenantDirectory(t *testing.T) {
	t.Parallel()
	module := demoWorkloadModule()
	if len(module.Requires) != 0 {
		t.Fatalf("demo.workload requires %v, want none", module.Requires)
	}
	body := `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",` +
		`"claims":{"role":"worker"},"account":"acct-service"}]}}}`
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(authntest.ConfigReaderAll(t, body, module), config.ModuleName)
	resolver, err := newDemoWorkloadResolver(reg)
	if err != nil {
		t.Fatalf("building the resolver: %v", err)
	}
	grant, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test",
		map[string]any{"role": "worker"}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if grant.Account != "acct-service" {
		t.Errorf("Resolve answered account %q, want acct-service", grant.Account)
	}
}

// TestWorkloadResolverRejectsWhatTheHostCannotBind checks that a token the binding cannot turn
// into a grant is rejected.
func TestWorkloadResolverRejectsWhatTheHostCannotBind(t *testing.T) {
	t.Parallel()
	longValue := strings.Repeat("v", authn.SessionWorkloadValueMax+1)
	cases := []struct {
		name     string
		bindings []demoWorkloadBinding
		claims   map[string]any
	}{
		{
			name:   "an empty binding list",
			claims: map[string]any{"role": "worker"},
		},
		{
			name: "a named attribute claim that is absent",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			claims: map[string]any{"role": "worker"},
		},
		{
			name: "a named attribute claim that is not a string",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			claims: map[string]any{"role": "worker", "repository": 7},
		},
		{
			name: "an attribute value over the bound",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			claims: map[string]any{"role": "worker", "repository": longValue},
		},
		{
			name: "an attribute value with a control character",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			claims: map[string]any{"role": "worker", "repository": "a\x01b"},
		},
		{
			name: "an attribute value that is not UTF-8",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			claims: map[string]any{"role": "worker", "repository": "a\xffb"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			resolver := &demoWorkloadResolver{bindings: c.bindings}
			if _, err := resolver.Resolve(t.Context(),
				demoWorkloadWorkload("https://issuer.test", c.claims)); !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("Resolve answered %v, want ErrWorkloadRejected", err)
			}
		})
	}
}

// TestWorkloadResolverRefusesBindingsItsPreparationCannotRunOn checks that a binding the resolver
// cannot run on fails preparation with the configuration error naming its key path.
func TestWorkloadResolverRefusesBindingsItsPreparationCannotRunOn(t *testing.T) {
	t.Parallel()
	tooMany := map[string]string{}
	for i := range authn.SessionWorkloadAttributesMax + 1 {
		tooMany[fmt.Sprintf("key%d", i)] = "claim"
	}
	tooLong := strings.Repeat("a", authn.SessionWorkloadKeyMax-len(authn.ReservedPrefixWorkload)+1)
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "a missing issuer",
			body: `{"demo":{"workload":{"bindings":[{"claims":{"role":"worker"},"account":"acct-service"}]}}}`,
			want: "demo.workload.bindings[0].issuer",
		},
		{
			name: "empty claims",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test","account":"acct-service"}]}}}`,
			want: "demo.workload.bindings[0].claims",
		},
		{
			name: "claims naming only registered claims",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",` +
				`"claims":{"iss":"https://issuer.test","aud":"speed"},"account":"acct-service"}]}}}`,
			want: "demo.workload.bindings[0].claims",
		},
		{
			name: "a missing account",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test","claims":{"role":"worker"}}]}}}`,
			want: "demo.workload.bindings[0].account",
		},
		{
			name: "an account not shaped as an account identifier",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",` +
				`"claims":{"role":"worker"},"account":"not an account id"}]}}}`,
			want: "demo.workload.bindings[0].account",
		},
		{
			name: "a tenant field the binding does not declare",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",` +
				`"claims":{"role":"worker"},"account":"acct-service","tenant":"acme"}]}}}`,
			want: "tenant",
		},
		{
			name: "an attribute key off the pattern",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test","claims":{"role":"worker"},` +
				`"account":"acct-service","attributes":{"Bad":"claim"}}]}}}`,
			want: "demo.workload.bindings[0].attributes[Bad]",
		},
		{
			name: "an attribute key over the bound once prefixed",
			body: fmt.Sprintf(`{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",`+
				`"claims":{"role":"worker"},"account":"acct-service","attributes":{%q:"claim"}}]}}}`,
				tooLong),
			want: "demo.workload.bindings[0].attributes",
		},
		{
			name: "too many attribute keys",
			body: func() string {
				entries := make([]string, 0, len(tooMany))
				for key := range tooMany {
					entries = append(entries, fmt.Sprintf("%q:%q", key, tooMany[key]))
				}
				return fmt.Sprintf(`{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",`+
					`"claims":{"role":"worker"},"account":"acct-service","attributes":{%s}}]}}}`,
					strings.Join(entries, ","))
			}(),
			want: "demo.workload.bindings[0].attributes",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			reader := authntest.ConfigReaderAll(t, c.body, demoWorkloadModule())
			_, err := readDemoWorkloadConfig(reader)
			if err == nil {
				t.Fatalf("the configuration passed, want the refusal to name %q", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the refusal %q does not name %q", err, c.want)
			}
		})
	}
}
