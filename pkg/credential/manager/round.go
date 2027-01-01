package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// renewRoundLimit is how many rows of each sort one round handles at most, and
// how many it reads at a time while looking for them. A row the round skips
// does not count toward it, and what is left waits for the next round. It is
// not a setting.
const renewRoundLimit = 200

// renewReasonExpired is the invalid_reason, and the reason of the invalidated
// event, of a credential whose deadline has passed.
const renewReasonExpired = "expired"

// renewRoundKey names one row of a tenant-scoped table.
type renewRoundKey struct {
	TenantID string
	ID       string
}

// renewRoundExpiry is a credential the expiry check looks at.
type renewRoundExpiry struct {
	TenantID       string
	ID             string
	ExpiresAt      int64
	ExpiryNotified *int64
}

// renewRoundUse is what the round reads of a use to judge whether it is
// active: requested and not idle.
type renewRoundUse struct {
	RenewBefore float64
	RequestedAt *int64
	// IdleAfter is the holder's, zero when the holder row is missing.
	IdleAfter int64
}

// renewRoundMark is what tells, after a renewal call, whether it renewed or
// failed.
type renewRoundMark struct {
	RenewedAt *int64
	Attempts  int64
}

// renewRoundHolderUse is a use whose value is issued per holder, as the round
// reads it to judge whether it is due: with its holder's idle_after, and the
// columns of its credential that tell whether it can be handed out and its
// deadline.
type renewRoundHolderUse struct {
	TenantID            string
	HolderKind          string
	HolderID            string
	Alias               string
	CredentialID        string
	RenewBefore         float64
	RequestedAt         *int64
	RenewedAt           *int64
	Attempts            int64
	ValueIssuedAt       *int64
	ValueExpiresAt      *int64
	IdleAfter           int64
	Kind                string
	Provider            string
	Disabled            bool
	AccountDisabled     bool
	MembershipSuspended bool
	ExpiresAt           *int64
}

// availability returns the columns of the credential kindRegistry.unavailable
// reads for a kind without a Signer, which every kind that can be renewed is.
func (u renewRoundHolderUse) availability() credentialRow {
	return credentialRow{
		Kind: u.Kind, Provider: u.Provider, Disabled: u.Disabled,
		AccountDisabled: u.AccountDisabled, MembershipSuspended: u.MembershipSuspended,
	}
}

// renewRoundShared is a credential whose uses share a value, as the round
// reads it to judge whether it is due.
type renewRoundShared struct {
	TenantID            string
	ID                  string
	Kind                string
	Provider            string
	Disabled            bool
	AccountDisabled     bool
	MembershipSuspended bool
	ExpiresAt           *int64
	RenewedAt           *int64
	Attempts            int64
	ValueIssuedAt       *int64
	ValueExpiresAt      *int64
}

// availability returns the columns of the credential kindRegistry.unavailable
// reads for a kind without a Signer, which every kind that can be renewed is.
func (c renewRoundShared) availability() credentialRow {
	return credentialRow{
		Kind: c.Kind, Provider: c.Provider, Disabled: c.Disabled,
		AccountDisabled: c.AccountDisabled, MembershipSuspended: c.MembershipSuspended,
	}
}

// renewRoundTenantState is what the round learned of a tenant's status: skip
// for a tenant deleted, unknown or unreadable, active for one that is neither
// that nor disabled.
type renewRoundTenantState struct {
	skip   bool
	active bool
}

// renewRoundWork is what one round found to do, by tenant.
type renewRoundWork struct {
	now         time.Time
	ratio       float64
	idleAfter   time.Duration
	notice      time.Duration
	states      map[string]renewRoundTenantState
	perHolder   map[string][]renewRoundHolderUse
	shared      map[string][]renewRoundShared
	revocations map[string][]string
	expired     map[string][]string
	deleting    map[string][]string
	expiring    map[string][]renewRoundExpiry
	sessions    map[string][]string
}

// tenants returns every tenant the work touches, sorted.
func (w *renewRoundWork) tenants() []string {
	seen := map[string]bool{}
	for _, ids := range []map[string][]string{w.revocations, w.expired, w.deleting, w.sessions} {
		for id := range ids {
			seen[id] = true
		}
	}
	for id := range w.perHolder {
		seen[id] = true
	}
	for id := range w.shared {
		seen[id] = true
	}
	for id := range w.expiring {
		seen[id] = true
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// renewRoundTally counts the renewals of one round.
type renewRoundTally struct {
	renewed int
	failed  int
}

// renewRound runs one round of the renewal loop: it renews the due values,
// revokes and deletes revocations, carries on unfinished deletions, checks
// deadlines and purges expired authorization sessions, tenant by tenant. A row
// that fails is logged and the round goes on. It answers an error only when
// the rows to handle cannot be read or ctx ends.
func (m *manager) renewRound(ctx context.Context) error {
	started := m.clock.Now()
	w, err := m.renewRoundCollect(ctx, started)
	if err != nil {
		return err
	}
	var tally renewRoundTally
	for _, tenantID := range w.tenants() {
		if ctx.Err() != nil {
			break
		}
		m.renewRoundTenant(ctx, tenantID, w, &tally)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("credential.manager: the renewal round: %w", context.Cause(ctx))
	}
	m.logger.Debug("credential.manager: a renewal round ended",
		slog.Int64("duration_ms", m.clock.Now().Sub(started).Milliseconds()),
		slog.Int("renewed", tally.renewed), slog.Int("failed", tally.failed))
	return nil
}

// renewRoundSession returns a handle bound to ctx that the tenant filter does
// not narrow; every statement here names the tenant itself.
func (m *manager) renewRoundSession(ctx context.Context) *gorm.DB {
	return m.db.WithContext(tenant.CrossTenant(ctx))
}

// renewRoundKinds returns the names of the kinds with a renewer, those that
// issue per holder and those whose uses share a value.
func (m *manager) renewRoundKinds() (perHolder, shared []string) {
	for _, k := range m.kinds.list() {
		switch {
		case k.Renewer == nil:
		case k.Renewer.PerHolder():
			perHolder = append(perHolder, k.Name)
		default:
			shared = append(shared, k.Name)
		}
	}
	return perHolder, shared
}

// renewRoundCollect reads, across tenants, the rows of each sort the round
// handles, at most renewRoundLimit of each. Rows of a tenant the round skips,
// and renewal candidates it finds idle, unavailable or not due, are passed
// over without counting. The renewal candidates are a coarse cut: a value
// without an expiry is never due, so a row is read when it has no value or its
// value expires, earliest expiry first.
func (m *manager) renewRoundCollect(ctx context.Context, now time.Time) (*renewRoundWork, error) {
	w := &renewRoundWork{
		now:       now,
		ratio:     m.tunables.renewBefore(ctx),
		idleAfter: m.tunables.useIdleAfter(ctx),
		notice:    max(m.tunables.expiryNotice(ctx), 0),
		states:    map[string]renewRoundTenantState{},
	}
	at := now.UnixMilli()
	db := m.renewRoundSession(ctx)
	present := func(tenantID string) bool { return !m.renewRoundState(ctx, w, tenantID).skip }
	active := func(tenantID string) bool { return m.renewRoundState(ctx, w, tenantID).active }
	valid := string(credential.StateValid)
	perHolderKinds, sharedKinds := m.renewRoundKinds()

	if len(perHolderKinds) > 0 {
		uses, err := renewRoundPage("the uses to renew", func(after *renewRoundHolderUse) *gorm.DB {
			q := db.Table(usesTable+" u").
				Select("u.tenant_id, u.holder_kind, u.holder_id, u.alias, u.credential_id, u.renew_before, u.requested_at,"+
					" u.renewed_at, u.attempts, u.value_issued_at, u.value_expires_at, COALESCE(h.idle_after, 0) AS idle_after,"+
					" c.kind, c.provider, c.disabled, c.account_disabled, c.membership_suspended, c.expires_at").
				Joins("JOIN "+credentialsTable+" c ON c.tenant_id = u.tenant_id AND c.id = u.credential_id").
				Joins("LEFT JOIN "+holdersTable+" h ON h.tenant_id = u.tenant_id AND h.kind = u.holder_kind AND h.id = u.holder_id").
				Where("u.requested_at IS NOT NULL AND u.credential_deleted = ? AND (u.next_attempt_at IS NULL OR u.next_attempt_at <= ?)"+
					" AND NOT (u.value_expires_at IS NULL AND u.value_issued_at IS NOT NULL)"+
					" AND c.kind IN ? AND c.state = ? AND c.deleting = ?", false, at, perHolderKinds, valid, false).
				Order("u.value_expires_at IS NOT NULL, u.value_expires_at, u.tenant_id, u.holder_kind, u.holder_id, u.alias")
			if after != nil {
				q = renewRoundAfterExpiry(q, "u.value_expires_at", after.ValueExpiresAt,
					"u.tenant_id, u.holder_kind, u.holder_id, u.alias", after.TenantID, after.HolderKind, after.HolderID, after.Alias)
			}
			return q
		}, func(u renewRoundHolderUse) bool {
			if !active(u.TenantID) || m.kinds.unavailable(ctx, u.availability()) != "" ||
				!renewRoundActive(u.RequestedAt, u.IdleAfter, w) {
				return false
			}
			ratio, _ := renewRatio([]float64{u.RenewBefore}, w.ratio)
			value := renewValue{present: u.ValueIssuedAt != nil, issuedAt: u.ValueIssuedAt, expiresAt: u.ValueExpiresAt}
			return renewDue(value, u.ExpiresAt, ratio, now)
		})
		if err != nil {
			return nil, err
		}
		w.perHolder = renewRoundGroup(uses, func(u renewRoundHolderUse) string { return u.TenantID })
	}

	if len(sharedKinds) > 0 {
		creds, err := renewRoundPage("the credentials to renew", func(after *renewRoundShared) *gorm.DB {
			q := db.Model(&credentialRow{}).
				Select("tenant_id, id, kind, provider, disabled, account_disabled, membership_suspended, expires_at,"+
					" renewed_at, attempts, value_issued_at, value_expires_at").
				Where("kind IN ? AND state = ? AND deleting = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)"+
					" AND NOT (value_expires_at IS NULL AND value_issued_at IS NOT NULL)"+
					" AND EXISTS (SELECT 1 FROM "+usesTable+" u WHERE u.tenant_id = "+credentialsTable+".tenant_id"+
					" AND u.credential_id = "+credentialsTable+".id AND u.credential_deleted = ? AND u.requested_at IS NOT NULL)",
					sharedKinds, valid, false, at, false).
				Order("value_expires_at IS NOT NULL, value_expires_at, tenant_id, id")
			if after != nil {
				q = renewRoundAfterExpiry(q, "value_expires_at", after.ValueExpiresAt, "tenant_id, id", after.TenantID, after.ID)
			}
			return q
		}, func(c renewRoundShared) bool {
			if !active(c.TenantID) || m.kinds.unavailable(ctx, c.availability()) != "" {
				return false
			}
			due, err := m.renewRoundSharedDue(ctx, c, w)
			if err != nil {
				m.renewRoundFailed(ctx, "read the uses of a credential", c.TenantID, c.ID, err)
			}
			return due
		})
		if err != nil {
			return nil, err
		}
		w.shared = renewRoundGroup(creds, func(c renewRoundShared) string { return c.TenantID })
	}

	var err error
	if w.revocations, err = renewRoundKeys("the revocations to make", "credential_id", present, func() *gorm.DB {
		return db.Model(&revocationRow{}).Select("DISTINCT tenant_id, credential_id AS id").
			Where("must_revoke = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)", true, at)
	}); err != nil {
		return nil, err
	}
	if w.expired, err = renewRoundKeys("the expired revocations", "id", present, func() *gorm.DB {
		return db.Model(&revocationRow{}).Select("tenant_id", "id").
			Where("must_revoke = ? AND value_expires_at IS NOT NULL AND value_expires_at <= ?", false, at)
	}); err != nil {
		return nil, err
	}
	if w.deleting, err = renewRoundKeys("the credentials being deleted", "id", present, func() *gorm.DB {
		return db.Model(&credentialRow{}).Select("tenant_id", "id").Where("deleting = ?", true)
	}); err != nil {
		return nil, err
	}
	if w.sessions, err = renewRoundKeys("the expired authorization sessions", "id", present, func() *gorm.DB {
		return db.Model(&authSessionRow{}).Select("tenant_id", "id").Where("expires_at <= " + m.stmts.Now)
	}); err != nil {
		return nil, err
	}

	expiring, err := renewRoundPage("the credentials near their deadline", func(after *renewRoundExpiry) *gorm.DB {
		q := db.Model(&credentialRow{}).Select("tenant_id", "id", "expires_at", "expiry_notified").
			Where("expires_at IS NOT NULL AND state = ? AND deleting = ? AND (expires_at <= ?"+
				" OR (expires_at <= ? AND (expiry_notified IS NULL OR expiry_notified <> expires_at)))",
				valid, false, at, at+w.notice.Milliseconds()).
			Order("expires_at, tenant_id, id")
		if after != nil {
			q = q.Where("(expires_at, tenant_id, id) > (?, ?, ?)", after.ExpiresAt, after.TenantID, after.ID)
		}
		return q
	}, func(e renewRoundExpiry) bool { return active(e.TenantID) })
	if err != nil {
		return nil, err
	}
	w.expiring = renewRoundGroup(expiring, func(e renewRoundExpiry) string { return e.TenantID })
	return w, nil
}

// renewRoundPage reads rows renewRoundLimit at a time, each page through
// next, which is given the last row of the page before or nil for the first,
// and keeps the rows keep accepts until it has renewRoundLimit of them or the
// rows run out.
func renewRoundPage[T any](what string, next func(after *T) *gorm.DB, keep func(T) bool) ([]T, error) {
	var out []T
	var after *T
	for {
		var page []T
		if err := next(after).Limit(renewRoundLimit).Scan(&page).Error; err != nil {
			return nil, fmt.Errorf("credential.manager: reading %s: %w", what, err)
		}
		for _, row := range page {
			if !keep(row) {
				continue
			}
			if out = append(out, row); len(out) == renewRoundLimit {
				return out, nil
			}
		}
		if len(page) < renewRoundLimit {
			return out, nil
		}
		after = &page[len(page)-1]
	}
}

// renewRoundAfterExpiry narrows q to the rows that follow, in the order
// expires IS NOT NULL, expires, cols, a row whose expires column holds
// expiresAt, nil for none, and whose cols hold key.
func renewRoundAfterExpiry(q *gorm.DB, expires string, expiresAt *int64, cols string, key ...any) *gorm.DB {
	rest := "(" + cols + ") > (" + strings.TrimSuffix(strings.Repeat("?, ", len(key)), ", ") + ")"
	if expiresAt == nil {
		return q.Where("("+expires+" IS NOT NULL OR "+rest+")", key...)
	}
	return q.Where("("+expires+" > ? OR ("+expires+" = ? AND "+rest+"))", append([]any{*expiresAt, *expiresAt}, key...)...)
}

// renewRoundKeys pages through the rows query selects as tenant_id and id, in
// that order, the id being the column column, and groups by tenant the IDs of
// up to renewRoundLimit of them whose tenant keep accepts.
func renewRoundKeys(what, column string, keep func(tenantID string) bool, query func() *gorm.DB) (map[string][]string, error) {
	keys, err := renewRoundPage(what, func(after *renewRoundKey) *gorm.DB {
		q := query().Order("tenant_id, id")
		if after != nil {
			q = q.Where("(tenant_id, "+column+") > (?, ?)", after.TenantID, after.ID)
		}
		return q
	}, func(k renewRoundKey) bool { return keep(k.TenantID) })
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, k := range keys {
		out[k.TenantID] = append(out[k.TenantID], k.ID)
	}
	return out, nil
}

func renewRoundGroup[T any](rows []T, tenantOf func(T) string) map[string][]T {
	out := map[string][]T{}
	for _, row := range rows {
		out[tenantOf(row)] = append(out[tenantOf(row)], row)
	}
	return out
}

// renewRoundState reads tenantID's status once per round and logs, once, why
// the round skips some of its work: a tenant deleted or unknown is skipped
// whole, and a disabled one gets no renewal and no expiry check.
func (m *manager) renewRoundState(ctx context.Context, w *renewRoundWork, tenantID string) renewRoundTenantState {
	if s, ok := w.states[tenantID]; ok {
		return s
	}
	var s renewRoundTenantState
	t, found, err := m.txCatalog.GetTx(ctx, m.renewRoundSession(ctx), tenant.ID(tenantID))
	switch {
	case err != nil:
		s.skip = true
		m.renewRoundFailed(ctx, "read the tenant", tenantID, "", err)
	case !found || t.Status == tenant.StatusDeleted:
		s.skip = true
		m.logger.Debug("credential.manager: the renewal round skips a deleted tenant", slog.String("tenant_id", tenantID))
	case t.Status == tenant.StatusActive:
		s.active = true
	default:
		m.logger.Debug("credential.manager: the renewal round skips renewals in a disabled tenant",
			slog.String("tenant_id", tenantID))
	}
	w.states[tenantID] = s
	return s
}

// renewRoundTenant handles one tenant's share of the round. A deleted or
// unknown tenant is skipped whole; a disabled one gets no renewal and no
// expiry check, while revocations, deletions and the purge go on.
func (m *manager) renewRoundTenant(ctx context.Context, tenantID string, w *renewRoundWork, tally *renewRoundTally) {
	state := m.renewRoundState(ctx, w, tenantID)
	if state.skip {
		return
	}
	entered, err := m.catalog.EnterRegistered(ctx, tenant.ID(tenantID))
	if err != nil {
		m.renewRoundFailed(ctx, "enter the tenant", tenantID, "", err)
		return
	}
	active := state.active
	if active {
		m.renewRoundRenewals(ctx, tenantID, w, tally)
	}
	m.renewRoundRevocations(ctx, entered, tenantID, w)
	for _, id := range w.deleting[tenantID] {
		if entered.Err() != nil {
			return
		}
		if err = m.deleter.deleteCredential(entered, tenantID, id, deleteRequestedForce); err != nil {
			m.renewRoundFailed(ctx, "carry on a deletion", tenantID, id, err)
		}
	}
	if active {
		for _, e := range w.expiring[tenantID] {
			if entered.Err() != nil {
				return
			}
			if err = m.renewRoundExpire(entered, e, w); err != nil {
				m.renewRoundFailed(ctx, "check a deadline", tenantID, e.ID, err)
			}
		}
	}
	if ids := w.sessions[tenantID]; len(ids) > 0 {
		err = m.renewRoundSession(entered).
			Where("tenant_id = ? AND id IN ? AND expires_at <= "+m.stmts.Now, tenantID, ids).
			Delete(&authSessionRow{}).Error
		if err != nil {
			m.renewRoundFailed(ctx, "purge the expired authorization sessions", tenantID, "", err)
		}
	}
}

// renewRoundFailed logs a row of the round that could not be handled, at Error,
// or at Debug once the round's context ctx is canceled. A step on one
// credential that finds it gone logs at Debug too: another path deleted it
// after the round collected it, so nothing is left to do.
func (m *manager) renewRoundFailed(ctx context.Context, what, tenantID, credentialID string, err error) {
	if credentialID != "" && errors.Is(err, credential.ErrNotFound) {
		m.logger.Debug("credential.manager: the renewal round found a credential already deleted",
			slog.String("tenant_id", tenantID), slog.String("credential_id", credentialID), slog.String("step", what))
		return
	}
	m.logger.Log(ctx, stopLevel(ctx, slog.LevelError), "credential.manager: the renewal round could not "+what,
		slog.String("tenant_id", tenantID), slog.String("credential_id", credentialID),
		slog.String("cause", err.Error()))
}

// renewRoundRenewals renews in the background the tenant's due values the
// round collected: each active use whose value issued per holder is due, and
// each shared value due with at least one active use.
func (m *manager) renewRoundRenewals(ctx context.Context, tenantID string, w *renewRoundWork, tally *renewRoundTally) {
	for _, u := range w.perHolder[tenantID] {
		if ctx.Err() != nil {
			return
		}
		target := renewTarget{
			tenant: tenantID, credentialID: u.CredentialID,
			holder: credential.Holder{Kind: u.HolderKind, ID: u.HolderID}, alias: u.Alias,
		}
		m.renewRoundRenew(ctx, target, renewRoundMark{RenewedAt: u.RenewedAt, Attempts: u.Attempts}, tally)
	}
	for _, c := range w.shared[tenantID] {
		if ctx.Err() != nil {
			return
		}
		m.renewRoundRenew(ctx, renewTarget{tenant: tenantID, credentialID: c.ID},
			renewRoundMark{RenewedAt: c.RenewedAt, Attempts: c.Attempts}, tally)
	}
}

// renewRoundActive reports whether a use last requested at requestedAt is
// active at w.now for a holder whose idle_after is idleAfter: -1 never idles,
// zero takes use-idle-after, and a use-idle-after of zero never idles. A use
// never requested is not active.
func renewRoundActive(requestedAt *int64, idleAfter int64, w *renewRoundWork) bool {
	if requestedAt == nil {
		return false
	}
	limit := time.Duration(idleAfter) * time.Millisecond
	if idleAfter == 0 {
		limit = w.idleAfter
	}
	if idleAfter < 0 || limit <= 0 {
		return true
	}
	return w.now.UnixMilli()-*requestedAt <= limit.Milliseconds()
}

// renewRoundSharedDue reports whether the shared value of c is due and at
// least one of the uses that refer to it is active.
func (m *manager) renewRoundSharedDue(ctx context.Context, c renewRoundShared, w *renewRoundWork) (bool, error) {
	var uses []renewRoundUse
	err := m.renewRoundSession(ctx).Table(usesTable+" u").
		Select("u.renew_before, u.requested_at, COALESCE(h.idle_after, 0) AS idle_after").
		Joins("LEFT JOIN "+holdersTable+" h ON h.tenant_id = u.tenant_id AND h.kind = u.holder_kind AND h.id = u.holder_id").
		Where("u.tenant_id = ? AND u.credential_id = ? AND u.credential_deleted = ?", c.TenantID, c.ID, false).
		Scan(&uses).Error
	if err != nil {
		return false, fmt.Errorf("credential.manager: reading the uses of credential %s: %w", c.ID, err)
	}
	active := false
	ratios := make([]float64, 0, len(uses))
	for _, u := range uses {
		ratios = append(ratios, u.RenewBefore)
		active = active || renewRoundActive(u.RequestedAt, u.IdleAfter, w)
	}
	ratio, ok := renewRatio(ratios, w.ratio)
	if !active || !ok {
		return false, nil
	}
	value := renewValue{present: c.ValueIssuedAt != nil, issuedAt: c.ValueIssuedAt, expiresAt: c.ValueExpiresAt}
	return renewDue(value, c.ExpiresAt, ratio, w.now), nil
}

// renewRoundRenew renews target in the background and counts the outcome by
// rereading its row against before: a new renewal instant is a renewal, a
// higher attempt count or an internal error a failure, and anything else, a
// lease held elsewhere or nothing left to do, neither.
func (m *manager) renewRoundRenew(ctx context.Context, target renewTarget, before renewRoundMark, tally *renewRoundTally) {
	if err := m.renewer.renew(ctx, target, renewBackground); err != nil {
		tally.failed++
		m.renewRoundFailed(ctx, "renew a credential", target.tenant, target.credentialID, err)
		return
	}
	q := m.renewRoundSession(ctx).Model(&credentialRow{}).Where("tenant_id = ? AND id = ?", target.tenant, target.credentialID)
	if target.holder != (credential.Holder{}) {
		q = m.renewRoundSession(ctx).Model(&useRow{}).Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
			target.tenant, target.holder.Kind, target.holder.ID, target.alias)
	}
	var after []renewRoundMark
	if err := q.Select("renewed_at", "attempts").Limit(1).Scan(&after).Error; err != nil {
		m.renewRoundFailed(ctx, "read a renewal back", target.tenant, target.credentialID, err)
		return
	}
	switch {
	case len(after) == 0:
	case after[0].Attempts > before.Attempts:
		tally.failed++
	case after[0].RenewedAt != nil && (before.RenewedAt == nil || *after[0].RenewedAt != *before.RenewedAt):
		tally.renewed++
	}
}

// renewRoundRevocations revokes the tenant's due revocations marked
// must-revoke, one credential after another and whether or not their value has
// expired, since they carry the old state; the revoker deletes a row once its
// call succeeds. It then deletes the unmarked revocations whose value has
// expired.
func (m *manager) renewRoundRevocations(ctx, entered context.Context, tenantID string, w *renewRoundWork) {
	for _, id := range w.revocations[tenantID] {
		if ctx.Err() != nil {
			return
		}
		if err := m.revoker.revokeMarked(ctx, tenantID, revokeSelector{credentialID: id}); err != nil {
			m.renewRoundFailed(ctx, "revoke", tenantID, id, err)
		}
	}
	if ids := w.expired[tenantID]; len(ids) > 0 {
		err := m.renewRoundSession(entered).
			Where("tenant_id = ? AND id IN ? AND must_revoke = ? AND value_expires_at <= ?",
				tenantID, ids, false, w.now.UnixMilli()).
			Delete(&revocationRow{}).Error
		if err != nil {
			m.renewRoundFailed(ctx, "delete the expired revocations", tenantID, "", err)
		}
	}
}

// renewRoundExpire publishes the expiring event of a credential whose deadline
// is within expiry-notice, once per deadline, or invalidates one whose deadline
// has passed. The notice is conditioned on the deadline and notice read, and
// the invalidation on the row's deadline having passed when it is written, so
// a replica that got there first, or a renewal or replacement since the read
// that moved the deadline, leaves nothing to do.
func (m *manager) renewRoundExpire(ctx context.Context, e renewRoundExpiry, w *renewRoundWork) error {
	return m.transact(tenant.CrossTenant(ctx), func(tx *gorm.DB) error {
		if e.ExpiresAt <= w.now.UnixMilli() {
			_, err := m.renewInvalidate(ctx, tx, e.TenantID, e.ID, renewReasonExpired, func(q *gorm.DB) *gorm.DB {
				return q.Where("expires_at IS NOT NULL AND expires_at <= ?", w.now.UnixMilli())
			})
			return err
		}
		if w.notice == 0 || (e.ExpiryNotified != nil && *e.ExpiryNotified == e.ExpiresAt) {
			return nil
		}
		q := tx.Model(&credentialRow{}).Where("tenant_id = ? AND id = ? AND state = ? AND expires_at = ?",
			e.TenantID, e.ID, string(credential.StateValid), e.ExpiresAt)
		if e.ExpiryNotified == nil {
			q = q.Where("expiry_notified IS NULL")
		} else {
			q = q.Where("expiry_notified = ?", *e.ExpiryNotified)
		}
		result := q.Update("expiry_notified", e.ExpiresAt)
		if result.Error != nil {
			return fmt.Errorf("credential.manager: recording the expiry notice of credential %s: %w", e.ID, result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		err := m.changes.stage(tx, event.Event{
			Type:     credential.EventCredentialExpiring,
			TenantID: e.TenantID,
			Payload:  credential.CredentialExpiring{CredentialID: e.ID, Deadline: time.UnixMilli(e.ExpiresAt).UTC()},
		})
		if err != nil {
			return fmt.Errorf("credential.manager: staging the expiry notice of credential %s: %w", e.ID, err)
		}
		return nil
	})
}
