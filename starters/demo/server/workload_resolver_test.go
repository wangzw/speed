package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
)

type fakeWorkloadAccounts struct {
	authn.Accounts
	ids   map[string]authn.AccountID
	calls []string
	err   error
}

func (f *fakeWorkloadAccounts) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	f.calls = append(f.calls, string(id))
	if f.err != nil {
		return authn.Account{}, f.err
	}
	if _, err := authn.ParseAccountID(string(id)); err != nil {
		return authn.Account{}, err
	}
	accountID, ok := f.ids[string(id)]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: accountID, Kind: authn.KindService, Status: authn.StatusActive}, nil
}

type fakeTenantDirectory struct {
	authn.TenantDirectory
	ids   map[string]string
	calls []string
	err   error
}

func (f *fakeTenantDirectory) TenantIDOf(_ context.Context, name string) (string, bool, error) {
	f.calls = append(f.calls, name)
	if f.err != nil {
		return "", false, f.err
	}
	id, ok := f.ids[name]
	return id, ok, nil
}

func demoWorkloadWorkload(issuer string, claims map[string]any) authn.Workload {
	return authn.Workload{Issuer: issuer, Subject: "repo:owner/repo", Claims: claims}
}

// TestWorkloadResolverTakesTheFirstMatchingBinding checks that the first binding whose issuer and
// claims match answers.
func TestWorkloadResolverTakesTheFirstMatchingBinding(t *testing.T) {
	t.Parallel()
	accounts := &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-first": "acct-first", "acct-second": "acct-second"}}
	tenants := &fakeTenantDirectory{ids: map[string]string{}}
	resolver := &demoWorkloadResolver{
		accounts: accounts,
		tenants:  tenants,
		bindings: []demoWorkloadBinding{
			{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-first"},
			{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-second"},
		},
	}

	grant, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test", map[string]any{"role": "worker"}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if grant.Account != "acct-first" {
		t.Errorf("Resolve answered account %q, want the first binding's %q", grant.Account, "acct-first")
	}
	if len(accounts.calls) != 1 || accounts.calls[0] != "acct-first" {
		t.Errorf("Resolve looked accounts up as %v, want one identifier lookup of the first binding", accounts.calls)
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
			accounts := &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}}
			resolver := &demoWorkloadResolver{
				accounts: accounts,
				tenants:  &fakeTenantDirectory{ids: map[string]string{}},
				bindings: []demoWorkloadBinding{
					{Issuer: "https://issuer.test", Claims: c.binding, Account: "acct-service"},
				},
			}
			_, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test", c.claims))
			if !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("Resolve answered %v, want ErrWorkloadRejected", err)
			}
			if len(accounts.calls) != 0 {
				t.Errorf("Resolve looked an account up for a token the binding does not match: %v", accounts.calls)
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
			accounts := &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}}
			resolver := &demoWorkloadResolver{
				accounts: accounts,
				tenants:  &fakeTenantDirectory{ids: map[string]string{}},
				bindings: []demoWorkloadBinding{
					{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service"},
				},
			}
			_, err := resolver.Resolve(t.Context(), demoWorkloadWorkload(c.issuer, map[string]any{"role": "worker"}))
			if !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("Resolve answered %v, want ErrWorkloadRejected", err)
			}
			if len(accounts.calls) != 0 {
				t.Errorf("Resolve looked an account up for a token from another issuer: %v", accounts.calls)
			}
		})
	}
}

// TestWorkloadResolverAnswersTheBoundFacts checks that a matching binding answers its account,
// tenant and attribute facts.
func TestWorkloadResolverAnswersTheBoundFacts(t *testing.T) {
	t.Parallel()
	accounts := &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}}
	tenants := &fakeTenantDirectory{ids: map[string]string{"acme": "tenant-acme"}}
	resolver := &demoWorkloadResolver{
		accounts: accounts,
		tenants:  tenants,
		bindings: []demoWorkloadBinding{{
			Issuer:     "https://issuer.test",
			Claims:     map[string]string{"role": "worker"},
			Account:    "acct-service",
			Tenant:     "acme",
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
	if grant.BoundTenant != "tenant-acme" {
		t.Errorf("the grant is bound to tenant %q, want the directory's identifier %q",
			grant.BoundTenant, "tenant-acme")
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

// TestWorkloadResolverLeavesTheBoundTenantEmptyWithoutOne checks that a binding with no tenant
// binds no tenant.
func TestWorkloadResolverLeavesTheBoundTenantEmptyWithoutOne(t *testing.T) {
	t.Parallel()
	resolver := &demoWorkloadResolver{
		accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
		tenants:  &fakeTenantDirectory{ids: map[string]string{"acme": "tenant-acme"}},
		bindings: []demoWorkloadBinding{
			{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service"},
		},
	}
	grant, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test",
		map[string]any{"role": "worker"}))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if grant.BoundTenant != "" {
		t.Errorf("a binding with no tenant bound the grant to %q, want no tenant", grant.BoundTenant)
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
		accounts *fakeWorkloadAccounts
		tenants  *fakeTenantDirectory
	}{
		{
			name:     "an empty binding list",
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker"},
		},
		{
			name: "an unknown account identifier",
			bindings: []demoWorkloadBinding{
				{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "missing"},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker"},
		},
		{
			name: "a malformed account identifier",
			bindings: []demoWorkloadBinding{
				{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "not an account"},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker"},
		},
		{
			name: "an unknown tenant name",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Tenant: "nowhere",
				},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker"},
		},
		{
			name: "a named attribute claim that is absent",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker"},
		},
		{
			name: "a named attribute claim that is not a string",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker", "repository": 7},
		},
		{
			name: "an attribute value over the bound",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker", "repository": longValue},
		},
		{
			name: "an attribute value with a control character",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker", "repository": "a\x01b"},
		},
		{
			name: "an attribute value that is not UTF-8",
			bindings: []demoWorkloadBinding{
				{
					Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
					Attributes: map[string]string{"repository": "repository"},
				},
			},
			accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
			tenants:  &fakeTenantDirectory{ids: map[string]string{}},
			claims:   map[string]any{"role": "worker", "repository": "a\xffb"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			resolver := &demoWorkloadResolver{accounts: c.accounts, tenants: c.tenants, bindings: c.bindings}
			if _, err := resolver.Resolve(t.Context(),
				demoWorkloadWorkload("https://issuer.test", c.claims)); !errors.Is(err, authn.ErrWorkloadRejected) {
				t.Fatalf("Resolve answered %v, want ErrWorkloadRejected", err)
			}
		})
	}
}

// TestWorkloadResolverReturnsALookupFailureAsItIs checks that a failed account lookup comes back
// unchanged, not as a rejection.
func TestWorkloadResolverReturnsALookupFailureAsItIs(t *testing.T) {
	t.Parallel()
	down := errors.New("the account store is down")
	resolver := &demoWorkloadResolver{
		accounts: &fakeWorkloadAccounts{err: down},
		tenants:  &fakeTenantDirectory{ids: map[string]string{}},
		bindings: []demoWorkloadBinding{
			{Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service"},
		},
	}
	_, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test",
		map[string]any{"role": "worker"}))
	if !errors.Is(err, down) {
		t.Fatalf("Resolve answered %v, want the lookup's own failure", err)
	}
	if errors.Is(err, authn.ErrWorkloadRejected) {
		t.Error("a failed lookup was reported as the host rejecting the workload")
	}
}

// TestWorkloadResolverReturnsATenantLookupFailureAsItIs checks that a failed tenant lookup comes
// back unchanged, not as a rejection.
func TestWorkloadResolverReturnsATenantLookupFailureAsItIs(t *testing.T) {
	t.Parallel()
	down := errors.New("the roster is down")
	resolver := &demoWorkloadResolver{
		accounts: &fakeWorkloadAccounts{ids: map[string]authn.AccountID{"acct-service": "acct-service"}},
		tenants:  &fakeTenantDirectory{err: down},
		bindings: []demoWorkloadBinding{
			{
				Issuer: "https://issuer.test", Claims: map[string]string{"role": "worker"}, Account: "acct-service",
				Tenant: "acme",
			},
		},
	}
	_, err := resolver.Resolve(t.Context(), demoWorkloadWorkload("https://issuer.test",
		map[string]any{"role": "worker"}))
	if !errors.Is(err, down) {
		t.Fatalf("Resolve answered %v, want the roster's own failure", err)
	}
	if errors.Is(err, authn.ErrWorkloadRejected) {
		t.Error("a failed tenant lookup was reported as the host rejecting the workload")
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
			body: `{"demo":{"workload":{"bindings":[{"claims":{"role":"worker"},"account":"service"}]}}}`,
			want: "demo.workload.bindings[0].issuer",
		},
		{
			name: "empty claims",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test","account":"service"}]}}}`,
			want: "demo.workload.bindings[0].claims",
		},
		{
			name: "claims naming only registered claims",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",` +
				`"claims":{"iss":"https://issuer.test","aud":"speed"},"account":"service"}]}}}`,
			want: "demo.workload.bindings[0].claims",
		},
		{
			name: "a missing account",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test","claims":{"role":"worker"}}]}}}`,
			want: "demo.workload.bindings[0].account",
		},
		{
			name: "an attribute key off the pattern",
			body: `{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test","claims":{"role":"worker"},` +
				`"account":"service","attributes":{"Bad":"claim"}}]}}}`,
			want: "demo.workload.bindings[0].attributes[Bad]",
		},
		{
			name: "an attribute key over the bound once prefixed",
			body: fmt.Sprintf(`{"demo":{"workload":{"bindings":[{"issuer":"https://issuer.test",`+
				`"claims":{"role":"worker"},"account":"service","attributes":{%q:"claim"}}]}}}`,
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
					`"claims":{"role":"worker"},"account":"service","attributes":{%s}}]}}}`,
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
