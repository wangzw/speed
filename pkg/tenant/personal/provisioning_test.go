package personal

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/tenant"
)

func provisioningProduct() (*product, *fakeTxCatalog, *fakeTxManager, *fakeMembershipWriter) {
	roster, manager, writer := &fakeTxCatalog{}, &fakeTxManager{}, &fakeMembershipWriter{}
	return &product{
		txRoster:         roster,
		txManager:        manager,
		membershipWriter: writer,
		catalog:          fakeCatalog{},
		audit:            &fakeAudit{},
	}, roster, manager, writer
}

// TestProvisionAccountWritesTheFivePiecesOnTheAccountTransaction checks the five
// writes on the account's transaction.
func TestProvisionAccountWritesTheFivePiecesOnTheAccountTransaction(t *testing.T) {
	tx := &gorm.DB{}
	p, roster, manager, writer := provisioningProduct()
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active",
		Username: "alice", DisplayName: "Alice",
	}
	ctx, _ := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccount(ctx, tx, facts); err != nil {
		t.Fatalf("provisioning: %v", err)
	}
	if roster.tx != tx || manager.tx != tx || writer.tx != tx {
		t.Fatalf("the writes did not all run on the account's transaction: roster=%p manager=%p writer=%p want %p",
			roster.tx, manager.tx, writer.tx, tx)
	}
	wantID := TenantID(authn.AccountID(facts.ID))
	if len(roster.created) != 1 {
		t.Fatalf("the seam wrote %d tenant row(s), want one", len(roster.created))
	}
	row := roster.created[0]
	if row.ID != wantID || row.Name != "alice" || row.Status != tenant.StatusActive ||
		row.OwnerAccount != facts.ID || row.Profile.DisplayName != facts.DisplayName {
		t.Errorf("the personal tenant is %+v, want id %q, name alice, owner %q and display name %q",
			row, wantID, facts.ID, facts.DisplayName)
	}
	if len(writer.put) != 1 || writer.put[0].Account != authn.AccountID(facts.ID) ||
		writer.put[0].Tenant != string(wantID) || !writer.put[0].Active ||
		writer.put[0].Source != personalMemberSource {
		t.Errorf("the seam wrote the membership %+v, want the account's active personal membership in %q",
			writer.put, wantID)
	}
	if len(manager.roles) != 1 || manager.roles[0].Role != personalTenantAdminRole ||
		manager.roles[0].DescriptionKey != personalTenantAdminDescriptionKey {
		t.Errorf("the seam wrote the roles %+v, want the tenant-admin role", manager.roles)
	}
	if len(manager.binding) != 1 || manager.binding[0].Account != facts.ID ||
		manager.binding[0].Role != personalTenantAdminRole {
		t.Errorf("the seam wrote the binding %+v, want the account bound to tenant-admin", manager.binding)
	}
}

// A user account always carries a username, so the seam refuses an empty one
// instead of deriving a name from the identifier.
func TestProvisionAccountRefusesAUserAccountWithoutAUsername(t *testing.T) {
	p, roster, manager, writer := provisioningProduct()
	facts := provisioning.AccountFacts{ID: "acc-1", Kind: string(authn.KindUser), Status: "active"}
	err := p.ProvisionAccount(context.Background(), &gorm.DB{}, facts)
	if err == nil {
		t.Fatal("provisioning a user account without a username succeeded")
	}
	if !strings.Contains(err.Error(), "username") {
		t.Errorf("the refusal %q does not name the missing username", err)
	}
	if len(roster.created)+len(manager.roles)+len(manager.binding)+len(writer.put) != 0 {
		t.Errorf("the refused provisioning wrote tenant=%v roles=%v bindings=%v memberships=%v",
			roster.created, manager.roles, manager.binding, writer.put)
	}
}

// A service account owns no organization: the seam is reached but writes
// nothing.
func TestProvisionAccountWritesNothingForAServiceAccount(t *testing.T) {
	p, roster, manager, writer := provisioningProduct()
	facts := provisioning.AccountFacts{ID: "svc-1", Kind: string(authn.KindService), Status: "active"}
	if err := p.ProvisionAccount(context.Background(), &gorm.DB{}, facts); err != nil {
		t.Fatalf("provisioning a service account: %v", err)
	}
	if len(roster.created)+len(manager.roles)+len(manager.binding)+len(writer.put) != 0 {
		t.Errorf("a service account was provisioned: tenant=%v roles=%v bindings=%v memberships=%v",
			roster.created, manager.roles, manager.binding, writer.put)
	}
}

// TestProvisionAccountReplaysOnAnExistingTenant checks that an existing tenant
// row is an idempotent replay and the remaining steps still run.
func TestProvisionAccountReplaysOnAnExistingTenant(t *testing.T) {
	p, roster, manager, writer := provisioningProduct()
	roster.createErr = tenant.ErrTenantExists
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	ctx, _ := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccount(ctx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("replaying provisioning: %v", err)
	}
	if len(writer.put) != 1 || len(manager.roles) != 1 || len(manager.binding) != 1 {
		t.Errorf("the replay wrote membership=%v roles=%v binding=%v, want all three steps",
			writer.put, manager.roles, manager.binding)
	}
}

// TestProvisionAccountNameConflictReturnsTheSentinel checks that a held name returns
// this module's sentinel, wrapping the roster's error and authn.ErrAccountExists.
func TestProvisionAccountNameConflictReturnsTheSentinel(t *testing.T) {
	p, roster, manager, writer := provisioningProduct()
	roster.createErr = tenant.ErrNameConflict
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	err := p.ProvisionAccount(context.Background(), &gorm.DB{}, facts)
	if !errors.Is(err, ErrNameConflict) {
		t.Fatalf("provisioning under a held name gave %v, want ErrNameConflict", err)
	}
	if !errors.Is(err, tenant.ErrNameConflict) {
		t.Errorf("the refusal does not wrap the roster's error: %v", err)
	}
	if !errors.Is(err, authn.ErrAccountExists) {
		t.Errorf("the refusal does not carry authn.ErrAccountExists, so the account module would call it unavailable: %v", err)
	}
	if len(writer.put)+len(manager.roles)+len(manager.binding) != 0 {
		t.Errorf("the refused provisioning wrote past the tenant row")
	}
}

// Any other tenant-row failure aborts before the remaining steps.
func TestProvisionAccountStopsOnAnyOtherFailure(t *testing.T) {
	p, roster, manager, writer := provisioningProduct()
	roster.createErr = errors.New("the roster is unavailable")
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	if err := p.ProvisionAccount(context.Background(), &gorm.DB{}, facts); err == nil {
		t.Fatal("provisioning with a failing roster succeeded")
	}
	if len(writer.put)+len(manager.roles)+len(manager.binding) != 0 {
		t.Errorf("the failed provisioning continued past the tenant row")
	}
}

// TestProvisionAccountRegistersEveryAfterCommitClosure checks that every
// transaction-aware write registers its after-commit work with the scope.
func TestProvisionAccountRegistersEveryAfterCommitClosure(t *testing.T) {
	p, roster, manager, writer := provisioningProduct()
	ctx, after := db.WithAfterCommit(context.Background())
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	if err := p.ProvisionAccount(ctx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("provisioning: %v", err)
	}
	after.Run(context.Background())
	if got := len(roster.after); got != 1 {
		t.Errorf("the tenant row registered %d closure(s), want one", got)
	}
	if got := len(writer.after); got != 1 {
		t.Errorf("the membership registered %d closure(s), want one", got)
	}
	if got := len(manager.after); got != 2 {
		t.Errorf("the policy writes registered %d closure(s), want the role and the binding; "+
			"an empty grant set registers none", got)
	}
	if rows := entriesOfAction(p.audit.(*fakeAudit).rows(), personalCreateAction); len(rows) != 1 {
		t.Errorf("the creation wrote %d audit row(s), want one", len(rows))
	}
}

// TestProvisionAccountWritesTheCreationAuditAfterTheCommit checks that the row
// is written once, after the commit, and not on a replay.
func TestProvisionAccountWritesTheCreationAuditAfterTheCommit(t *testing.T) {
	p, roster, _, _ := provisioningProduct()
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	ctx, after := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccount(ctx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("provisioning: %v", err)
	}
	if rows := entriesOfAction(p.audit.(*fakeAudit).rows(), personalCreateAction); len(rows) != 0 {
		t.Errorf("the audit row was written before the commit: %+v", rows)
	}
	after.Run(context.Background())
	rows := entriesOfAction(p.audit.(*fakeAudit).rows(), personalCreateAction)
	if len(rows) != 1 || rows[0].Object != facts.Username {
		t.Errorf("the creation wrote the audit rows %+v, want one row on the name %q", rows, facts.Username)
	}

	roster.createErr = tenant.ErrTenantExists
	replayCtx, replayAfter := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccount(replayCtx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("replaying provisioning: %v", err)
	}
	replayAfter.Run(context.Background())
	if rows := entriesOfAction(p.audit.(*fakeAudit).rows(), personalCreateAction); len(rows) != 1 {
		t.Errorf("the replay wrote a second audit row: %+v", rows)
	}
}

// TestProvisionAccountDeletionWritesThroughTheAccountTransaction checks that a deletion
// clears the policy and writes the tombstone in the account's transaction.
func TestProvisionAccountDeletionWritesThroughTheAccountTransaction(t *testing.T) {
	tx := &gorm.DB{}
	p, roster, manager, _ := provisioningProduct()
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	ctx, after := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccountDeletion(ctx, tx, facts); err != nil {
		t.Fatalf("provisioning the deletion: %v", err)
	}
	if roster.tx != tx || manager.tx != tx {
		t.Fatalf("the deletion did not run on the account's transaction")
	}
	wantID := TenantID(authn.AccountID(facts.ID))
	if len(manager.cleared) != 1 || manager.cleared[0] != facts.ID {
		t.Errorf("the deletion cleared %v, want the account's bindings", manager.cleared)
	}
	if len(manager.removed) != 1 || manager.removed[0] != personalTenantAdminRole {
		t.Errorf("the deletion removed %v, want the tenant-admin role", manager.removed)
	}
	if len(roster.deleted) != 1 || roster.deleted[0] != wantID {
		t.Errorf("the deletion tombstoned %v, want %q", roster.deleted, wantID)
	}
	after.Run(context.Background())
	if len(manager.after) != 2 || len(roster.after) != 1 {
		t.Errorf("the deletion registered %d policy and %d roster closure(s), want 2 and 1",
			len(manager.after), len(roster.after))
	}
	rows := entriesOfAction(p.audit.(*fakeAudit).rows(), personalDeleteAction)
	if len(rows) != 1 || rows[0].Object != "alice" {
		t.Errorf("the deletion wrote the audit rows %+v, want one row on the name %q", rows, "alice")
	}
}

// TestProvisionAccountDeletionToleratesABuiltinRoleAndAMissingRow checks that a
// builtin role refusal and an absent row are both tolerated.
func TestProvisionAccountDeletionToleratesABuiltinRoleAndAMissingRow(t *testing.T) {
	p, roster, manager, _ := provisioningProduct()
	manager.deleteRoleErr = authz.ErrBuiltinRole
	roster.deleteErr = tenant.ErrInvalidTenant
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	ctx, _ := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccountDeletion(ctx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("deleting with a builtin role and no row: %v", err)
	}
}

// A service account owns no organization, so its deletion writes nothing.
func TestProvisionAccountDeletionWritesNothingForAServiceAccount(t *testing.T) {
	p, roster, manager, _ := provisioningProduct()
	facts := provisioning.AccountFacts{ID: "svc-1", Kind: string(authn.KindService), Status: "active"}
	ctx, after := db.WithAfterCommit(context.Background())
	if err := p.ProvisionAccountDeletion(ctx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("deleting a service account: %v", err)
	}
	if len(roster.deleted)+len(manager.cleared)+len(manager.removed) != 0 {
		t.Errorf("a service account's deletion wrote something")
	}
	after.Run(context.Background())
}

// TestProvisionAccountWithoutAnAfterCommitScopeFails checks that provisioning on
// a context no after-commit scope covers fails instead of dropping the work.
func TestProvisionAccountWithoutAnAfterCommitScopeFails(t *testing.T) {
	p, _, _, _ := provisioningProduct()
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	if err := p.ProvisionAccount(context.Background(), &gorm.DB{}, facts); !errors.Is(err, db.ErrNoAfterCommit) {
		t.Fatalf("provisioning without an after-commit scope returned %v, want db.ErrNoAfterCommit", err)
	}
}

// TestProvisionAccountLogsAClosureThatFailsAfterTheCommit checks that a closure failing after the
// commit is logged as a warning naming its cause, and that the closures after it still run.
func TestProvisionAccountLogsAClosureThatFailsAfterTheCommit(t *testing.T) {
	p, _, _, writer := provisioningProduct()
	p.audit.(*fakeAudit).err = errors.New("the audit store is down")
	var out bytes.Buffer
	p.logger = slog.New(slog.NewTextHandler(&out, nil))
	ctx, after := db.WithAfterCommit(context.Background())
	facts := provisioning.AccountFacts{
		ID: "acc-1", Kind: string(authn.KindUser), Status: "active", Username: "alice",
	}
	if err := p.ProvisionAccount(ctx, &gorm.DB{}, facts); err != nil {
		t.Fatalf("provisioning: %v", err)
	}
	after.Run(context.Background())
	logged := out.String()
	for _, want := range []string{
		"level=WARN",
		ModuleName + ": the work left for after the account's commit failed; this process may serve a " +
			"snapshot older than the write",
		`cause="the audit store is down"`,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("the log %q does not carry %q", logged, want)
		}
	}
	if got := len(writer.after); got != 1 {
		t.Errorf("the membership closure registered after the failing audit ran %d time(s), want once", got)
	}
}
