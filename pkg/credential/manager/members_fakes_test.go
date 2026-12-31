package manager

import (
	"context"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// The doubles below follow the seam doubles of fakes_test.go: each scripted
// method records its call before its function field runs, and answers zero
// values and nil when the field is not set. Methods the cases of this unit do
// not script fall through to the embedded interface, which is nil, so calling
// one panics.

// memberFakeAccounts is an authn.Accounts double that scripts Get.
type memberFakeAccounts struct {
	authn.Accounts

	getFn func(ctx context.Context, id authn.AccountID) (authn.Account, error)

	getCalls fakeCalls[authn.AccountID]
}

var _ authn.Accounts = (*memberFakeAccounts)(nil)

func (a *memberFakeAccounts) Get(ctx context.Context, id authn.AccountID) (authn.Account, error) {
	a.getCalls.record(id)
	if a.getFn == nil {
		return authn.Account{}, nil
	}
	return a.getFn(ctx, id)
}

// memberMembershipCall is one Membership or IsMember call of a
// memberFakeMemberships.
type memberMembershipCall struct {
	Tenant  string
	Account authn.AccountID
}

// memberFakeMemberships is an authn.Memberships double that scripts
// Membership and records IsMember, which no case expects to be called.
type memberFakeMemberships struct {
	authn.Memberships

	membershipFn func(ctx context.Context, tenant string, id authn.AccountID) (authn.Membership, bool, error)

	membershipCalls fakeCalls[memberMembershipCall]
	isMemberCalls   fakeCalls[memberMembershipCall]
}

var _ authn.Memberships = (*memberFakeMemberships)(nil)

func (f *memberFakeMemberships) Membership(
	ctx context.Context, tenantID string, id authn.AccountID,
) (authn.Membership, bool, error) {
	f.membershipCalls.record(memberMembershipCall{Tenant: tenantID, Account: id})
	if f.membershipFn == nil {
		return authn.Membership{}, false, nil
	}
	return f.membershipFn(ctx, tenantID, id)
}

func (f *memberFakeMemberships) IsMember(_ context.Context, id authn.AccountID, tenantID string) (bool, error) {
	f.isMemberCalls.record(memberMembershipCall{Tenant: tenantID, Account: id})
	return false, nil
}

// memberAuditRow is one entry of a memberAuditTrail with the tenant and the
// actor of the context it was recorded under, empty when the context has none.
type memberAuditRow struct {
	Action       string
	Tenant       string
	Actor        string
	CredentialID string
}

// memberAuditTrail is an audit.Audit double that records, with each entry, what
// the journal takes from the context: the tenant and the actor.
type memberAuditTrail struct {
	rows fakeCalls[memberAuditRow]
}

var _ audit.Audit = (*memberAuditTrail)(nil)

func (a *memberAuditTrail) Record(ctx context.Context, e audit.Entry) error {
	row := memberAuditRow{Action: e.Action, CredentialID: e.Detail[auditCredentialIDKey]}
	if id, ok := tenant.FromContext(ctx); ok {
		row.Tenant = string(id)
	}
	if id, ok := authn.FromContext(ctx); ok {
		row.Actor = id.Key()
	}
	a.rows.record(row)
	return nil
}

// memberFakeTxCatalog wraps the roster's catalog.TxCatalog and, when getTxFn
// is set, answers GetTx with it instead, for a case whose roster read fails.
type memberFakeTxCatalog struct {
	catalog.TxCatalog

	getTxFn func(ctx context.Context, tx *gorm.DB, id tenant.ID) (tenant.Tenant, bool, error)

	getTxCalls fakeCalls[tenant.ID]
}

var _ catalog.TxCatalog = (*memberFakeTxCatalog)(nil)

func (c *memberFakeTxCatalog) GetTx(ctx context.Context, tx *gorm.DB, id tenant.ID) (tenant.Tenant, bool, error) {
	c.getTxCalls.record(id)
	if c.getTxFn == nil {
		return c.TxCatalog.GetTx(ctx, tx, id)
	}
	return c.getTxFn(ctx, tx, id)
}
