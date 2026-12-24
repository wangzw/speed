package policy

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// TestTheModuleProvidesTheServiceSecretPolicy checks that the module provides the service secret policy non-exclusively.
func TestTheModuleProvidesTheServiceSecretPolicy(t *testing.T) {
	for _, provision := range Module().Provides {
		if provision.Token != (*authn.ServiceSecretPolicy)(nil) {
			continue
		}
		if provision.Exclusive {
			t.Error("the policy module provides authn.ServiceSecretPolicy exclusively; it must be non-exclusive")
		}
		return
	}
	t.Error("the policy module's descriptor does not provide authn.ServiceSecretPolicy")
}

// TestIssuableAcceptsASubsetAndRefusesAnExtraPermission checks that Issuable accepts a subset and refuses an extra permission.
func TestIssuableAcceptsASubsetAndRefusesAnExtraPermission(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, "acme", "issuer")
	mustPutGrant(t, ctx, f, "acme", "issuer", "account", "read")
	mustPutGrant(t, ctx, f, "acme", "issuer", "role", "read")
	mustPutRole(t, ctx, f, "acme", "target")
	mustPutGrant(t, ctx, f, "acme", "target", "account", "read")
	mustPutBinding(t, ctx, f, "acme", "issuer-acc", "issuer")
	mustPutBinding(t, ctx, f, "acme", "target-acc", "target")

	if err := f.Issuable(ctx, "acme", "issuer-acc", "target-acc"); err != nil {
		t.Fatalf("Issuable(target subset of issuer) = %v, want nil", err)
	}
	mustPutGrant(t, ctx, f, "acme", "target", "audit", "read")
	if err := f.Issuable(ctx, "acme", "issuer-acc", "target-acc"); !errors.Is(err, authn.ErrSecretEscalation) {
		t.Fatalf("Issuable(target holds audit.read) = %v, want ErrSecretEscalation", err)
	}
	mustPutGrant(t, ctx, f, "acme", "issuer", "audit", "read")
	if err := f.Issuable(ctx, "acme", "issuer-acc", "target-acc"); err != nil {
		t.Fatalf("Issuable(after the issuer gains audit.read) = %v, want nil", err)
	}
}

// TestIssuableComparesInTheTenantsPolicyDomain checks that Issuable compares in the tenant's policy domain.
func TestIssuableComparesInTheTenantsPolicyDomain(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	system := authn.SystemTenant
	mustPutRole(t, ctx, f, system, "issuer")
	mustPutGrant(t, ctx, f, system, "issuer", "account", "read")
	mustPutRole(t, ctx, f, system, "target")
	mustPutGrant(t, ctx, f, system, "target", "account", "read")
	mustPutBinding(t, ctx, f, system, "issuer-acc", "issuer")
	mustPutBinding(t, ctx, f, system, "target-acc", "target")
	mustPutRole(t, ctx, f, "acme", "target")
	mustPutGrant(t, ctx, f, "acme", "target", "settings", "write")
	mustPutBinding(t, ctx, f, "acme", "target-acc", "target")

	if err := f.Issuable(ctx, system, "issuer-acc", "target-acc"); err != nil {
		t.Fatalf("Issuable(system) = %v, want nil: a business-domain grant does not count in the platform domain", err)
	}
	if err := f.Issuable(ctx, "acme", "issuer-acc", "target-acc"); !errors.Is(err, authn.ErrSecretEscalation) {
		t.Fatalf("Issuable(acme) = %v, want ErrSecretEscalation", err)
	}
}

// TestIssuableRefusesAnEscalationInTheSystemTenant checks that Issuable refuses an escalation in the system tenant's platform domain.
func TestIssuableRefusesAnEscalationInTheSystemTenant(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, authn.SystemTenant, "issuer")
	mustPutGrant(t, ctx, f, authn.SystemTenant, "issuer", "account", "read")
	mustPutRole(t, ctx, f, authn.SystemTenant, "target")
	mustPutGrant(t, ctx, f, authn.SystemTenant, "target", "account", "read")
	mustPutGrant(t, ctx, f, authn.SystemTenant, "target", "audit", "read")
	mustPutBinding(t, ctx, f, authn.SystemTenant, "issuer-acc", "issuer")
	mustPutBinding(t, ctx, f, authn.SystemTenant, "target-acc", "target")

	if err := f.Issuable(ctx, authn.SystemTenant, "issuer-acc", "target-acc"); !errors.Is(err, authn.ErrSecretEscalation) {
		t.Fatalf("Issuable(system) = %v, want ErrSecretEscalation", err)
	}
}

type cancelAfterFirstErr struct {
	context.Context
	calls atomic.Int32
}

func (c *cancelAfterFirstErr) Err() error {
	if c.calls.Add(1) > 1 {
		return context.Canceled
	}
	return nil
}

// TestIssuableReportsAFailedTargetReadAsUnavailable checks that Issuable reports a failed target read as unavailable.
func TestIssuableReportsAFailedTargetReadAsUnavailable(t *testing.T) {
	f := newFixture(t)
	ctx := &cancelAfterFirstErr{Context: t.Context()}
	if err := f.Issuable(ctx, "acme", "issuer-acc", "target-acc"); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("Issuable with the target read failing gave %v, want authn.ErrUnavailable", err)
	}
}

// TestIssuableReportsAnUnloadedSnapshotOrCancelledContextAsUnavailable checks that Issuable reports an unloaded snapshot or cancelled context as unavailable.
func TestIssuableReportsAnUnloadedSnapshotOrCancelledContextAsUnavailable(t *testing.T) {
	t.Run("unloaded snapshot", func(t *testing.T) {
		p := newProductOver(t)
		if err := p.Issuable(t.Context(), "acme", "issuer", "target"); !errors.Is(err, authn.ErrUnavailable) {
			t.Errorf("Issuable on an unloaded product gave %v, want authn.ErrUnavailable", err)
		}
	})
	t.Run("cancelled context", func(t *testing.T) {
		f := newFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := f.Issuable(ctx, "acme", "issuer", "target"); !errors.Is(err, authn.ErrUnavailable) {
			t.Errorf("Issuable with a cancelled context gave %v, want authn.ErrUnavailable", err)
		}
	})
}

// TestIssuableRefusesEmptyArguments checks that Issuable refuses empty arguments.
func TestIssuableRefusesEmptyArguments(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name           string
		tenant         string
		issuer, target authn.AccountID
	}{
		{"tenant", "", "issuer", "target"},
		{"issuer", "acme", "", "target"},
		{"target", "acme", "issuer", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := f.Issuable(t.Context(), tc.tenant, tc.issuer, tc.target)
			if !errors.Is(err, authn.ErrInvalidArgument) {
				t.Errorf("Issuable with an empty %s gave %v, want authn.ErrInvalidArgument", tc.name, err)
			}
		})
	}
}
