package admin

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/policy"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

type platformServiceAccounts struct{ authn.Accounts }

func (platformServiceAccounts) Get(context.Context, authn.AccountID) (authn.Account, error) {
	return authn.Account{Kind: authn.KindService}, nil
}

type platformNonMemberChecker struct{}

func (platformNonMemberChecker) IsMember(context.Context, string, string) (bool, error) {
	return false, nil
}

func withRealPolicyManager(t *testing.T, accounts authn.Accounts, checker authz.MembershipChecker,
	action func(context.Context, authz.Manager) error,
) {
	t.Helper()
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "authz.db"), nil)
	handle := database.DB()
	for _, statement := range []string{
		`CREATE TABLE authz_roles (
			tenant_id TEXT NOT NULL CHECK (tenant_id <> ''), role TEXT NOT NULL,
			builtin BOOLEAN NOT NULL, description_key TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL,
			PRIMARY KEY (tenant_id, role))`,
		`CREATE TABLE authz_grants (
			tenant_id TEXT NOT NULL CHECK (tenant_id <> ''), role TEXT NOT NULL,
			resource TEXT NOT NULL, action TEXT NOT NULL, created_at DATETIME NOT NULL,
			PRIMARY KEY (tenant_id, role, resource, action))`,
		`CREATE TABLE authz_bindings (
			tenant_id TEXT NOT NULL CHECK (tenant_id <> ''), account_id TEXT NOT NULL,
			role TEXT NOT NULL, granted_at DATETIME NOT NULL,
			PRIMARY KEY (tenant_id, account_id, role))`,
	} {
		if err := handle.Exec(statement).Error; err != nil {
			t.Fatalf("creating a policy table: %v", err)
		}
	}
	policyModule := policy.Module()
	reader := authntest.ConfigReaderAll(t, `{}`, policyModule)
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(policyModule)
	reg.Register(core.Module{
		Name:     "stand-in.database",
		Provides: []core.Provision{{Token: (*db.Database)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return database, nil },
	})
	names := []string{policy.ModuleName, "stand-in.database"}
	if accounts != nil {
		reg.Register(core.Module{
			Name:     "stand-in.accounts",
			Provides: []core.Provision{{Token: (*authn.Accounts)(nil)}},
		})
		reg.Supply(accounts, "stand-in.accounts")
		names = append(names, "stand-in.accounts")
	}
	if checker != nil {
		reg.Register(core.Module{
			Name:     "stand-in.membership",
			Provides: []core.Provision{{Token: (*authz.MembershipChecker)(nil)}},
		})
		reg.Supply(checker, "stand-in.membership")
		names = append(names, "stand-in.membership")
	}
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: names,
		Action: func(ctx context.Context, reg *core.Registry) error {
			manager, err := core.Resolve[authz.Manager](reg)
			if err != nil {
				return err
			}
			return action(ctx, manager)
		},
	})
	if err != nil {
		t.Fatalf("driving the policy module: %v", err)
	}
}

// TestBindingABusinessTenantsServiceAccountInThePlatformDomainIsA400 checks that binding a business tenant's service account to a platform-domain role is a 400.
func TestBindingABusinessTenantsServiceAccountInThePlatformDomainIsA400(t *testing.T) {
	withRealPolicyManager(t, platformServiceAccounts{}, platformNonMemberChecker{},
		func(ctx context.Context, manager authz.Manager) error {
			if err := manager.PutRole(ctx, authz.RoleRecord{
				Tenant: string(authz.PlatformDomain), Role: "editor", DescriptionKey: "k",
			}); err != nil {
				return fmt.Errorf("PutRole(system, editor): %w", err)
			}
			r := newRig(t)
			r.p.manager = manager

			w := r.serve(writeRoute(r.p, bindingPutOperation.Handle(r.p.handleBindingPut)), http.MethodPut,
				"/api/v1/system/tenants/system/bindings/sa-1/editor",
				params("tenant", "system", "account", "sa-1", "role", "editor"), nil)
			if w.Code != http.StatusBadRequest {
				t.Errorf("binding a business tenant's service account to a platform-domain role answered %d, want 400", w.Code)
			}
			if p := decodeProblem(t, w.Body.String()); p.Type != "urn:speed:authz:bad-request" {
				t.Errorf("the 400's type = %q, want urn:speed:authz:bad-request", p.Type)
			}
			bindings, err := manager.Bindings(ctx, string(authz.PlatformDomain))
			if err != nil {
				return fmt.Errorf("reading the platform bindings: %w", err)
			}
			if len(bindings) != 0 {
				t.Errorf("Bindings(system) = %v, want none: the refused binding was written", bindings)
			}
			return nil
		})
}
