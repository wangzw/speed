package sso

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/clock"
	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
)

type failingBus struct{}

func (failingBus) Subscribe(string, string, event.Handler) {}

func (failingBus) Publish(context.Context, event.Event) error {
	return errors.New("the bus is unreachable")
}

type claimState struct {
	Domain      string     `gorm:"column:domain"`
	IDPID       string     `gorm:"column:idp_id"`
	TenantID    string     `gorm:"column:tenant_id"`
	VerifyToken string     `gorm:"column:verify_token"`
	VerifiedAt  *time.Time `gorm:"column:verified_at"`
	ReleasedAt  *time.Time `gorm:"column:released_at"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
}

// releaseProviderBeforeVerify releases the provider from a raw callback just before the verification statement runs.
func (r *rig) releaseProviderBeforeVerify(idpID string, at time.Time) {
	r.t.Helper()
	released := false
	if err := r.h.Callback().Raw().Before("gorm:raw").Register("release-provider-before-verify", func(tx *gorm.DB) {
		if released || !strings.Contains(tx.Statement.SQL.String(), "UPDATE "+domainTable+" SET verified_at") {
			return
		}
		released = true
		if err := r.h.Exec("UPDATE "+idpTable+" SET released_at = ? WHERE id = ?", clock.UTC(at), idpID).Error; err != nil {
			r.t.Fatalf("releasing the provider before the verification statement: %v", err)
		}
	}); err != nil {
		r.t.Fatalf("registering the release callback: %v", err)
	}
}

// waitForABackendWaiting polls pg_stat_activity until a backend of this database is blocked on a lock.
func (r *rig) waitForABackendWaiting(t *testing.T, what string) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		var waiting int64
		if err := r.h.Raw("SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()").
			Scan(&waiting).Error; err != nil {
			t.Fatalf("reading pg_stat_activity: %v", err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never waited on a lock", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// releaseProviderBeforeClaim releases the provider from a raw callback just before the claim statement runs.
func (r *rig) releaseProviderBeforeClaim(idpID string, at time.Time) {
	r.t.Helper()
	released := false
	if err := r.h.Callback().Raw().Before("gorm:raw").Register("release-provider-before-claim", func(tx *gorm.DB) {
		if released || !strings.Contains(tx.Statement.SQL.String(), "INSERT INTO "+domainTable) {
			return
		}
		released = true
		if err := r.h.Exec("UPDATE "+idpTable+" SET released_at = ? WHERE id = ?", clock.UTC(at), idpID).Error; err != nil {
			r.t.Fatalf("releasing the provider before the claim statement: %v", err)
		}
	}); err != nil {
		r.t.Fatalf("registering the release callback: %v", err)
	}
}

func (r *rig) releaser(t *testing.T) provisioning.TenantSSOReleaser {
	t.Helper()
	releaser, ok := any(r.p).(provisioning.TenantSSOReleaser)
	if !ok {
		t.Fatal("authn.sso delivers no TenantSSOReleaser")
	}
	return releaser
}

func (r *rig) release(t *testing.T, tenant string) func(context.Context) error {
	t.Helper()
	tx := r.h.Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the release transaction: %v", tx.Error)
	}
	after, err := r.releaser(t).ReleaseTenantSSOTx(context.Background(), tx, tenant)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("ReleaseTenantSSOTx(%s): %v", tenant, err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("committing the release of %s: %v", tenant, err)
	}
	return after
}

func (r *rig) claimsOf(tenant string) []claimState {
	r.t.Helper()
	var rows []claimState
	if err := r.h.Table(domainTable).Where("tenant_id = ?", tenant).Order("domain ASC").Scan(&rows).Error; err != nil {
		r.t.Fatalf("reading the claims of %s: %v", tenant, err)
	}
	return rows
}

func (r *rig) providerRow(id string) idpRow {
	r.t.Helper()
	var row idpRow
	if err := r.h.Where("id = ?", id).Take(&row).Error; err != nil {
		r.t.Fatalf("reading the provider %s: %v", id, err)
	}
	return row
}

func (r *rig) insertReleasedClaim(domain, idpID, tenant, token string, verified bool, createdAt, releasedAt time.Time) {
	r.t.Helper()
	var verifiedAt any
	if verified {
		verifiedAt = clock.UTC(createdAt)
	}
	err := r.h.Exec("INSERT INTO "+domainTable+
		" (domain, idp_id, tenant_id, verify_token, verified_at, released_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		domain, idpID, tenant, token, verifiedAt, clock.UTC(releasedAt), clock.UTC(createdAt)).Error
	if err != nil {
		r.t.Fatalf("inserting a released claim: %v", err)
	}
}

func (r *rig) providerReleasedAt(id string) *time.Time {
	r.t.Helper()
	var rows []struct {
		ReleasedAt *time.Time `gorm:"column:released_at"`
	}
	if err := r.h.Table(idpTable).Select("released_at").Where("id = ?", id).Limit(1).Scan(&rows).Error; err != nil {
		r.t.Fatalf("reading the release marker of provider %s: %v", id, err)
	}
	if len(rows) == 0 {
		r.t.Fatalf("the provider %s is not there", id)
	}
	return rows[0].ReleasedAt
}

// TestReleaseTenantSSOTxReleasesProvidersAndClaims checks that one release disables the tenant's enabled providers, marks every provider released, releases every claim and publishes one disabled change per provider it disabled.
func TestReleaseTenantSSOTxReleasesProvidersAndClaims(t *testing.T) {
	r := newRigSQLite(t)
	ctx := context.Background()

	live := r.verified("acme", "live", "example.com")
	if _, err := r.p.ClaimDomain(ctx, live.ID, "pending.example.com"); err != nil {
		t.Fatalf("ClaimDomain pending: %v", err)
	}
	off := r.putOIDC("acme", "off")
	if _, err := r.p.Put(ctx, authn.SSOProvider{
		ID: off.ID, Tenant: "acme", Protocol: "oidc", Name: "off", Enabled: false,
		Provisioning: "jit", UsernameStrategy: "user-confirm", Config: oidcConfig(),
	}, nil); err != nil {
		t.Fatalf("disabling a provider: %v", err)
	}
	globex := r.putOIDC("globex", "globex")

	liveBefore, err := r.p.Get(ctx, live.ID)
	if err != nil {
		t.Fatalf("Get before the release: %v", err)
	}
	offBefore, err := r.p.Get(ctx, off.ID)
	if err != nil {
		t.Fatalf("Get the disabled provider before the release: %v", err)
	}
	offRowBefore := r.providerRow(off.ID)
	eventsBefore := len(r.bus.published())
	releaseAt := base.Add(time.Hour)
	r.clock.advance(time.Hour)

	after := r.release(t, "acme")
	if after == nil {
		t.Fatal("the release of a tenant with an enabled provider returned no after")
	}
	if runErr := after(ctx); runErr != nil {
		t.Fatalf("after: %v", runErr)
	}

	published := r.bus.published()[eventsBefore:]
	var changes []authn.IDPChanged
	for _, evt := range published {
		if evt.Type != authn.EventIDPChanged {
			continue
		}
		var payload authn.IDPChanged
		if decodeErr := event.DecodePayload(evt.Payload, &payload); decodeErr != nil {
			t.Fatalf("decoding a change event: %v", decodeErr)
		}
		changes = append(changes, payload)
	}
	if len(changes) != 1 || changes[0].IDPID != live.ID || changes[0].Change != changeDisabled {
		t.Errorf("the release published %+v, want one disabled change for %s", changes, live.ID)
	}

	liveAfter, err := r.p.Get(ctx, live.ID)
	if err != nil {
		t.Fatalf("Get after the release: %v", err)
	}
	if liveAfter.Enabled {
		t.Error("the released tenant's enabled provider is still enabled")
	}
	if liveAfter.Version != liveBefore.Version+1 {
		t.Errorf("the released provider's version = %d, want %d", liveAfter.Version, liveBefore.Version+1)
	}
	if row := r.providerRow(live.ID); !row.UpdatedAt.Equal(releaseAt) {
		t.Errorf("the released provider's updated_at = %v, want %v", row.UpdatedAt, releaseAt)
	}

	offAfter, err := r.p.Get(ctx, off.ID)
	if err != nil {
		t.Fatalf("Get the disabled provider after the release: %v", err)
	}
	if offAfter.Enabled {
		t.Error("the already disabled provider is enabled after the release")
	}
	if offAfter.Version != offBefore.Version {
		t.Errorf("the already disabled provider's version = %d, want it unchanged at %d",
			offAfter.Version, offBefore.Version)
	}
	if offRowAfter := r.providerRow(off.ID); !offRowAfter.UpdatedAt.Equal(offRowBefore.UpdatedAt) {
		t.Errorf("the already disabled provider's updated_at = %v, want it unchanged at %v",
			offRowAfter.UpdatedAt, offRowBefore.UpdatedAt)
	}

	claims := r.claimsOf("acme")
	if len(claims) != 2 {
		t.Fatalf("the released tenant's claims = %+v, want the two rows kept", claims)
	}
	for _, claim := range claims {
		if claim.ReleasedAt == nil || !claim.ReleasedAt.Equal(releaseAt) {
			t.Errorf("the claim of %s has released_at %v, want %v", claim.Domain, claim.ReleasedAt, releaseAt)
		}
		switch claim.Domain {
		case "example.com":
			if claim.VerifiedAt == nil {
				t.Error("the release cleared a verified claim's verification")
			}
		case "pending.example.com":
			if claim.VerifiedAt != nil {
				t.Error("the release verified an unverified claim")
			}
		}
	}
	if n := r.count(idpTable); n != 3 {
		t.Errorf("the provider rows = %d, want every row kept", n)
	}
	if n := r.count(domainTable); n != 2 {
		t.Errorf("the claim rows = %d, want every row kept", n)
	}
	for _, held := range []struct {
		id   string
		name string
	}{{live.ID, "the enabled provider"}, {off.ID, "the already disabled provider"}} {
		if got := r.providerReleasedAt(held.id); got == nil || !got.Equal(releaseAt) {
			t.Errorf("%s has released_at %v, want %v", held.name, got, releaseAt)
		}
	}
	if got := r.providerReleasedAt(globex.ID); got != nil {
		t.Errorf("another tenant's provider has released_at %v, want none", got)
	}

	if got, discoverErr := r.p.Discover(ctx, "example.com"); discoverErr != nil || len(got) != 0 {
		t.Errorf("Discover of the released domain = %+v, %v, want none", got, discoverErr)
	}

	token, err := r.p.ClaimDomain(ctx, globex.ID, "example.com")
	if err != nil {
		t.Fatalf("ClaimDomain of the released domain: %v", err)
	}
	r.publishTXT("example.com", token)
	if verifyErr := r.p.VerifyDomain(ctx, globex.ID, "example.com"); verifyErr != nil {
		t.Fatalf("VerifyDomain of the released domain: %v", verifyErr)
	}
	got, err := r.p.Discover(ctx, "example.com")
	if err != nil {
		t.Fatalf("Discover after the domain was reclaimed: %v", err)
	}
	if len(got) != 1 || got[0].ID != globex.ID {
		t.Errorf("Discover after the domain was reclaimed = %+v, want only %s", got, globex.ID)
	}
}

// TestARepeatedReleaseChangesNothing checks that a second release moves no row, keeps the first release's instants and runs no after.
func TestARepeatedReleaseChangesNothing(t *testing.T) {
	r := newRigSQLite(t)
	ctx := context.Background()
	live := r.verified("acme", "live", "example.com")
	off := r.putOIDC("acme", "off")
	if _, err := r.p.Put(ctx, authn.SSOProvider{
		ID: off.ID, Tenant: "acme", Protocol: "oidc", Name: "off", Enabled: false,
		Provisioning: "jit", UsernameStrategy: "user-confirm", Config: oidcConfig(),
	}, nil); err != nil {
		t.Fatalf("disabling a provider: %v", err)
	}
	releaseAt := base.Add(time.Hour)
	r.clock.advance(time.Hour)

	first := r.release(t, "acme")
	if first == nil {
		t.Fatal("the first release returned no after")
	}
	if err := first(ctx); err != nil {
		t.Fatalf("the first release's after: %v", err)
	}
	before, err := r.p.Get(ctx, live.ID)
	if err != nil {
		t.Fatalf("Get after the first release: %v", err)
	}
	events := len(r.bus.published())
	r.clock.advance(time.Hour)

	if after := r.release(t, "acme"); after != nil {
		t.Fatal("a second release returned an after, want nil")
	}
	after, err := r.p.Get(ctx, live.ID)
	if err != nil {
		t.Fatalf("Get after the second release: %v", err)
	}
	if after.Version != before.Version {
		t.Errorf("a second release moved the provider's version to %d, want it unchanged at %d",
			after.Version, before.Version)
	}
	for _, id := range []string{live.ID, off.ID} {
		if got := r.providerReleasedAt(id); got == nil || !got.Equal(releaseAt) {
			t.Errorf("the provider %s has released_at %v after the second release, want %v", id, got, releaseAt)
		}
	}
	for _, claim := range r.claimsOf("acme") {
		if claim.ReleasedAt == nil || !claim.ReleasedAt.Equal(releaseAt) {
			t.Errorf("the claim of %s has released_at %v after the second release, want %v",
				claim.Domain, claim.ReleasedAt, releaseAt)
		}
	}
	if n := len(r.bus.published()); n != events {
		t.Errorf("a second release published %d events, want none", n-events)
	}
}

// TestAReleaseInARolledBackTransactionLeavesEveryRow checks that a release writes only through the caller's transaction.
func TestAReleaseInARolledBackTransactionLeavesEveryRow(t *testing.T) {
	r := newRigSQLite(t)
	ctx := context.Background()
	live := r.verified("acme", "live", "example.com")
	before, err := r.p.Get(ctx, live.ID)
	if err != nil {
		t.Fatalf("Get before the rollback: %v", err)
	}

	tx := r.h.Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the release transaction: %v", tx.Error)
	}
	if _, releaseErr := r.releaser(t).ReleaseTenantSSOTx(ctx, tx, "acme"); releaseErr != nil {
		_ = tx.Rollback()
		t.Fatalf("ReleaseTenantSSOTx: %v", releaseErr)
	}
	if rollbackErr := tx.Rollback().Error; rollbackErr != nil {
		t.Fatalf("rolling the release back: %v", rollbackErr)
	}

	after, err := r.p.Get(ctx, live.ID)
	if err != nil {
		t.Fatalf("Get after the rollback: %v", err)
	}
	if !after.Enabled || after.Version != before.Version {
		t.Errorf("after the rollback the provider is %+v, want it unchanged", after)
	}
	if got := r.providerReleasedAt(live.ID); got != nil {
		t.Errorf("after the rollback the provider has released_at %v, want none", got)
	}
	claims := r.claimsOf("acme")
	if len(claims) != 1 || claims[0].ReleasedAt != nil {
		t.Errorf("after the rollback the claims are %+v, want them unchanged", claims)
	}
}

// TestAReleaseWhoseEventBusFailsWarnsOnceAndReturnsNil checks that a failing publication is one Warn and a nil after.
func TestAReleaseWhoseEventBusFailsWarnsOnceAndReturnsNil(t *testing.T) {
	r := newRigSQLite(t)
	r.putOIDC("acme", "live")
	r.p.bus = failingBus{}

	after := r.release(t, "acme")
	if after == nil {
		t.Fatal("the release returned no after")
	}
	if err := after(context.Background()); err != nil {
		t.Fatalf("after returned %v, want nil", err)
	}
	if got := r.logs.lines("WARN", "idp.changed"); len(got) != 1 {
		t.Errorf("the failing bus wrote %d Warns, want one; the log was:\n%s", len(got), r.logs.String())
	}
}

// TestDiscoverLeavesOutAReleasedVerifiedClaim checks that discovery ignores a released claim even of an enabled provider.
func TestDiscoverLeavesOutAReleasedVerifiedClaim(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("acme", "live")
	r.insertReleasedClaim("example.com", idp.ID, "acme", "t", true, base, base)

	got, err := r.p.Discover(context.Background(), "example.com")
	if err != nil || len(got) != 0 {
		t.Errorf("Discover of a released verified claim = %+v, %v, want none", got, err)
	}
}

// TestReverifyLeavesOutAReleasedClaim checks that Reverify neither looks up nor withdraws a released claim.
func TestReverifyLeavesOutAReleasedClaim(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.putOIDC("acme", "live")
	r.insertReleasedClaim("example.com", idp.ID, "acme", "t", true, base, base)
	lookups := 0
	r.p.lookup = func(context.Context, string) ([]string, error) {
		lookups++
		return nil, nil
	}
	events := len(r.bus.published())

	if err := r.p.ReverifyDomains(context.Background(), idp.ID); err != nil {
		t.Fatalf("ReverifyDomains: %v", err)
	}
	if lookups != 0 {
		t.Errorf("ReverifyDomains looked up %d times, want none for a released claim", lookups)
	}
	if n := len(r.bus.published()); n != events {
		t.Errorf("ReverifyDomains published %d events over a released claim, want none", n-events)
	}
}

// TestVerifyDomainWritesNothingOnAReleasedClaim checks that a released claim is never marked verified.
func TestVerifyDomainWritesNothingOnAReleasedClaim(t *testing.T) {
	r := newRigSQLite(t)
	ctx := context.Background()
	idp := r.putOIDC("acme", "live")
	token, err := r.p.ClaimDomain(ctx, idp.ID, "example.com")
	if err != nil {
		t.Fatalf("ClaimDomain: %v", err)
	}
	if err := r.h.Exec("UPDATE "+domainTable+" SET released_at = ? WHERE idp_id = ? AND domain = ?",
		clock.UTC(base), idp.ID, "example.com").Error; err != nil {
		t.Fatalf("releasing the claim: %v", err)
	}
	r.publishTXT("example.com", token)

	if err := r.p.VerifyDomain(ctx, idp.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimNotFound) {
		t.Errorf("VerifyDomain on a released claim returned %v, want authn.ErrDomainClaimNotFound", err)
	}
	claims := r.claimsOf("acme")
	if len(claims) != 1 || claims[0].VerifiedAt != nil || claims[0].ReleasedAt == nil {
		t.Errorf("after VerifyDomain the claim is %+v, want it still released and unverified", claims)
	}
}

// TestVerifyDomainDoesNotVerifyAClaimReleasedDuringTheLookup checks that a claim released between the read and the write stays unverified.
func TestVerifyDomainDoesNotVerifyAClaimReleasedDuringTheLookup(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		idp := r.putOIDC("acme", "live")
		token, err := r.p.ClaimDomain(ctx, idp.ID, "example.com")
		if err != nil {
			t.Fatalf("ClaimDomain: %v", err)
		}
		r.p.lookup = func(context.Context, string) ([]string, error) {
			if err := r.h.Exec("UPDATE "+domainTable+" SET released_at = ? WHERE tenant_id = ? AND released_at IS NULL",
				clock.UTC(base), "acme").Error; err != nil {
				t.Fatalf("releasing the claim during the lookup: %v", err)
			}
			return []string{"speed-authn=" + token}, nil
		}

		if err := r.p.VerifyDomain(ctx, idp.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimNotFound) {
			t.Errorf("VerifyDomain of a claim released during the lookup returned %v, want authn.ErrDomainClaimNotFound", err)
		}
		claims := r.claimsOf("acme")
		if len(claims) != 1 || claims[0].VerifiedAt != nil || claims[0].ReleasedAt == nil {
			t.Errorf("after the race the claim is %+v, want it still released and unverified", claims)
		}
		if hasChange(r.bus.changes(idp.ID), changeDomainVerified) {
			t.Error("VerifyDomain published a domain-verified change for a write it did not make")
		}
	}
	forEachDialect(t, run)
}

// TestClaimDomainWritesNothingWhenTheProviderIsReleasedDuringTheCall checks that ClaimDomain writes nothing for a provider released between the call's reads and its write.
func TestClaimDomainWritesNothingWhenTheProviderIsReleasedDuringTheCall(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		idp := r.putOIDC("acme", "live")
		r.releaseProviderBeforeClaim(idp.ID, base)

		if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("ClaimDomain on a provider released during the call returned %v, want ErrProviderNotFound", err)
		}
		if n := r.count(domainTable); n != 0 {
			t.Errorf("the claim wrote %d row(s), want none", n)
		}
	}
	forEachDialect(t, run)
}

// TestClaimDomainAnswersNotFoundForAReleasedProvider checks that a provider released before the call takes no claim.
func TestClaimDomainAnswersNotFoundForAReleasedProvider(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		idp := r.putOIDC("acme", "live")
		if err := r.h.Exec("UPDATE "+idpTable+" SET released_at = ? WHERE id = ?",
			clock.UTC(base), idp.ID).Error; err != nil {
			t.Fatalf("releasing the provider: %v", err)
		}

		if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("ClaimDomain on a released provider returned %v, want ErrProviderNotFound", err)
		}
		if n := r.count(domainTable); n != 0 {
			t.Errorf("the claim wrote %d row(s), want none", n)
		}
	}
	forEachDialect(t, run)
}

// TestVerifyDomainWritesNothingWhenTheProviderIsReleasedBeforeTheWrite checks that VerifyDomain writes nothing for a provider released between the read and the write.
func TestVerifyDomainWritesNothingWhenTheProviderIsReleasedBeforeTheWrite(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		idp := r.putOIDC("acme", "live")
		token, err := r.p.ClaimDomain(ctx, idp.ID, "example.com")
		if err != nil {
			t.Fatalf("ClaimDomain: %v", err)
		}
		r.publishTXT("example.com", token)
		r.releaseProviderBeforeVerify(idp.ID, base)

		if err := r.p.VerifyDomain(ctx, idp.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimNotFound) {
			t.Errorf("VerifyDomain on a provider released before the write returned %v, want authn.ErrDomainClaimNotFound", err)
		}
		claims := r.claimsOf("acme")
		if len(claims) != 1 || claims[0].VerifiedAt != nil || claims[0].ReleasedAt != nil {
			t.Errorf("after the race the claim is %+v, want it unverified and unreleased", claims)
		}
		if hasChange(r.bus.changes(idp.ID), changeDomainVerified) {
			t.Error("VerifyDomain published a domain-verified change for a write it did not make")
		}
	}
	forEachDialect(t, run)
}

// TestClaimDomainAnswersNotFoundForAReleasedProviderBeforeTheClaimedDomain checks that a released provider is refused before another tenant's verified domain is considered.
func TestClaimDomainAnswersNotFoundForAReleasedProviderBeforeTheClaimedDomain(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		r.verified("globex", "other", "example.com")
		idp := r.putOIDC("acme", "live")
		if err := r.h.Exec("UPDATE "+idpTable+" SET released_at = ? WHERE id = ?",
			clock.UTC(base), idp.ID).Error; err != nil {
			t.Fatalf("releasing the provider: %v", err)
		}

		if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("ClaimDomain of a released provider over a domain another tenant verified returned %v, want ErrProviderNotFound", err)
		}
		if n := r.count(domainTable); n != 1 {
			t.Errorf("the refused claim changed the claim rows to %d, want the other tenant's one", n)
		}
	}
	forEachDialect(t, run)
}

// TestVerifyDomainAnswersNoClaimForAReleasedProvider checks that a claim of a released provider is never verified.
func TestVerifyDomainAnswersNoClaimForAReleasedProvider(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		idp := r.putOIDC("acme", "live")
		token, err := r.p.ClaimDomain(ctx, idp.ID, "example.com")
		if err != nil {
			t.Fatalf("ClaimDomain: %v", err)
		}
		if err := r.h.Exec("UPDATE "+idpTable+" SET released_at = ? WHERE id = ?",
			clock.UTC(base), idp.ID).Error; err != nil {
			t.Fatalf("releasing the provider: %v", err)
		}
		r.publishTXT("example.com", token)

		if err := r.p.VerifyDomain(ctx, idp.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimNotFound) {
			t.Errorf("VerifyDomain on a released provider returned %v, want authn.ErrDomainClaimNotFound", err)
		}
		claims := r.claimsOf("acme")
		if len(claims) != 1 || claims[0].VerifiedAt != nil {
			t.Errorf("after the call the claim is %+v, want it unverified", claims)
		}
	}
	forEachDialect(t, run)
}

// TestVerifyDomainAnswersNoClaimForAReleasedProviderWithoutALookup checks that a claim of a released provider is refused before the TXT lookup.
func TestVerifyDomainAnswersNoClaimForAReleasedProviderWithoutALookup(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		idp := r.putOIDC("acme", "live")
		if _, err := r.p.ClaimDomain(ctx, idp.ID, "example.com"); err != nil {
			t.Fatalf("ClaimDomain: %v", err)
		}
		if err := r.h.Exec("UPDATE "+idpTable+" SET released_at = ? WHERE id = ?",
			clock.UTC(base), idp.ID).Error; err != nil {
			t.Fatalf("releasing the provider: %v", err)
		}
		lookups := 0
		r.p.lookup = func(context.Context, string) ([]string, error) {
			lookups++
			return nil, errors.New("the lookup must not run")
		}

		if err := r.p.VerifyDomain(ctx, idp.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimNotFound) {
			t.Errorf("VerifyDomain of a released provider returned %v, want authn.ErrDomainClaimNotFound", err)
		}
		if lookups != 0 {
			t.Errorf("VerifyDomain looked up %d times, want none for a released provider", lookups)
		}
	}
	forEachDialect(t, run)
}

// TestClaimDomainDoesNotRewriteAReleasedClaim checks that the claim upsert leaves a released claim untouched.
func TestClaimDomainDoesNotRewriteAReleasedClaim(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		idp := r.putOIDC("acme", "live")
		r.insertReleasedClaim("example.com", idp.ID, "acme", "released-token", false, base, base)
		before := r.claimsOf("acme")

		if _, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com"); !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("ClaimDomain of a released claim returned %v, want ErrProviderNotFound", err)
		}
		after := r.claimsOf("acme")
		if len(after) != 1 || after[0].VerifyToken != before[0].VerifyToken ||
			!after[0].CreatedAt.Equal(before[0].CreatedAt) ||
			after[0].ReleasedAt == nil || before[0].ReleasedAt == nil ||
			!after[0].ReleasedAt.Equal(*before[0].ReleasedAt) {
			t.Errorf("the released claim changed from %+v to %+v, want it untouched", before, after)
		}
	}
	forEachDialect(t, run)
}

// TestClaimDomainLeavesAClaimItReleasedUntouched checks that claiming again after a release writes nothing to the claim it left.
func TestClaimDomainLeavesAClaimItReleasedUntouched(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		idp := r.putOIDC("acme", "live")
		if _, err := r.p.ClaimDomain(ctx, idp.ID, "example.com"); err != nil {
			t.Fatalf("ClaimDomain: %v", err)
		}
		before := r.claimsOf("acme")
		if after := r.release(t, "acme"); after != nil {
			if err := after(ctx); err != nil {
				t.Fatalf("the release's after: %v", err)
			}
		}

		if _, err := r.p.ClaimDomain(ctx, idp.ID, "example.com"); !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("ClaimDomain after the release returned %v, want ErrProviderNotFound", err)
		}
		after := r.claimsOf("acme")
		if len(after) != 1 || after[0].VerifyToken != before[0].VerifyToken ||
			!after[0].CreatedAt.Equal(before[0].CreatedAt) || after[0].ReleasedAt == nil {
			t.Errorf("the released claim changed from %+v to %+v, want its token and creation time untouched", before, after)
		}
	}
	forEachDialect(t, run)
}

// TestPutDoesNotReenableAReleasedProvider checks that a released provider cannot be written through Put.
func TestPutDoesNotReenableAReleasedProvider(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		idp := r.putOIDC("acme", "live")
		if after := r.release(t, "acme"); after != nil {
			if err := after(ctx); err != nil {
				t.Fatalf("the release's after: %v", err)
			}
		}
		released, err := r.p.Get(ctx, idp.ID)
		if err != nil {
			t.Fatalf("Get after the release: %v", err)
		}
		releasedAt := r.providerReleasedAt(idp.ID)

		if _, putErr := r.p.Put(ctx, authn.SSOProvider{
			ID: idp.ID, Tenant: "acme", Protocol: "oidc", Name: "live", Enabled: true,
			Provisioning: "jit", UsernameStrategy: "user-confirm", Config: oidcConfig(),
		}, nil); !errors.Is(putErr, ErrProviderNotFound) {
			t.Errorf("Put of a released provider returned %v, want ErrProviderNotFound", putErr)
		}
		got, err := r.p.Get(ctx, idp.ID)
		if err != nil {
			t.Fatalf("Get after the refused Put: %v", err)
		}
		if got.Enabled || got.Version != released.Version {
			t.Errorf("after the refused Put the provider is %+v, want it still disabled at version %d",
				got, released.Version)
		}
		if marker := r.providerReleasedAt(idp.ID); releasedAt == nil || marker == nil || !marker.Equal(*releasedAt) {
			t.Errorf("after the refused Put the provider's released_at is %v, want %v", marker, releasedAt)
		}
	}
	forEachDialect(t, run)
}

// TestReverifyPublishesNothingWhenTheClaimIsReleasedDuringTheLookup checks that a withdrawal that changed no row publishes no change.
func TestReverifyPublishesNothingWhenTheClaimIsReleasedDuringTheLookup(t *testing.T) {
	r := newRigSQLite(t)
	idp := r.verified("acme", "live", "example.com")
	r.p.lookup = func(context.Context, string) ([]string, error) {
		if err := r.h.Exec("UPDATE "+domainTable+" SET released_at = ? WHERE tenant_id = ? AND released_at IS NULL",
			clock.UTC(base), "acme").Error; err != nil {
			t.Fatalf("releasing the claim during the lookup: %v", err)
		}
		return nil, nil
	}
	events := len(r.bus.published())

	if err := r.p.ReverifyDomains(context.Background(), idp.ID); err != nil {
		t.Fatalf("ReverifyDomains: %v", err)
	}
	if n := len(r.bus.published()); n != events {
		t.Errorf("ReverifyDomains published %d events for a row it did not change, want none", n-events)
	}
	claims := r.claimsOf("acme")
	if len(claims) != 1 || claims[0].VerifiedAt == nil || claims[0].ReleasedAt == nil {
		t.Errorf("the released claim is %+v, want it still verified and released", claims)
	}
}

// TestClaimDomainWaitsForAConcurrentReleaseOnPostgres checks that the claim statement takes a share lock on the provider row on PostgreSQL.
func TestClaimDomainWaitsForAConcurrentReleaseOnPostgres(t *testing.T) {
	for _, d := range dialects {
		if d.name != "postgres" {
			continue
		}
		t.Run(d.name, func(t *testing.T) {
			r := newRig(t, openDialect(t, d.name))
			idp := r.putOIDC("acme", "live")

			tx := r.h.Begin()
			if tx.Error != nil {
				t.Fatalf("beginning the release transaction: %v", tx.Error)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := r.releaser(t).ReleaseTenantSSOTx(context.Background(), tx, "acme"); err != nil {
				t.Fatalf("releasing the tenant in the open transaction: %v", err)
			}

			done := make(chan error, 1)
			go func() {
				_, err := r.p.ClaimDomain(context.Background(), idp.ID, "example.com")
				done <- err
			}()
			r.waitForABackendWaiting(t, "ClaimDomain")
			if err := tx.Commit().Error; err != nil {
				t.Fatalf("committing the release: %v", err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, ErrProviderNotFound) {
					t.Errorf("ClaimDomain after the release committed returned %v, want ErrProviderNotFound", err)
				}
			case <-time.After(coretest.Scale(30 * time.Second)):
				t.Fatal("ClaimDomain did not return after the release committed")
			}
			if n := r.count(domainTable); n != 0 {
				t.Errorf("the claim wrote %d row(s), want none", n)
			}
		})
	}
}

// TestDeleteDoesNotDeadlockWithAClaimOnPostgres checks that a delete waiting for the provider row leaves no deadlock with a transaction that then locks the claim row.
func TestDeleteDoesNotDeadlockWithAClaimOnPostgres(t *testing.T) {
	for _, d := range dialects {
		if d.name != "postgres" {
			continue
		}
		t.Run(d.name, func(t *testing.T) {
			r := newRig(t, openDialect(t, d.name))
			ctx := context.Background()
			idp := r.putOIDC("acme", "live")
			if _, err := r.p.ClaimDomain(ctx, idp.ID, "example.com"); err != nil {
				t.Fatalf("ClaimDomain: %v", err)
			}

			blocker := r.h.Begin()
			if blocker.Error != nil {
				t.Fatalf("beginning the blocker transaction: %v", blocker.Error)
			}
			defer func() { _ = blocker.Rollback() }()
			if err := blocker.Exec("SELECT 1 FROM "+idpTable+" WHERE id = ? FOR SHARE", idp.ID).Error; err != nil {
				t.Fatalf("taking the provider share lock: %v", err)
			}

			done := make(chan error, 1)
			go func() { done <- r.p.Delete(context.Background(), idp.ID) }()
			r.waitForABackendWaiting(t, "Delete")

			if err := blocker.Exec("SELECT 1 FROM "+domainTable+" WHERE idp_id = ? FOR UPDATE", idp.ID).Error; err != nil {
				t.Fatalf("taking the claim row lock after the delete started: %v", err)
			}
			if err := blocker.Commit().Error; err != nil {
				t.Fatalf("committing the blocker: %v", err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Delete after the blocker committed: %v", err)
				}
			case <-time.After(coretest.Scale(30 * time.Second)):
				t.Fatal("Delete did not return after the blocker committed")
			}
			if n := r.count(idpTable); n != 0 {
				t.Errorf("the provider rows = %d after the delete, want none", n)
			}
			if n := r.count(domainTable); n != 0 {
				t.Errorf("the claim rows = %d after the delete, want none", n)
			}
		})
	}
}

// TestSweepKeepsAReleasedClaim checks that the sweep keeps a released claim and still removes a stale unreleased one.
func TestSweepKeepsAReleasedClaim(t *testing.T) {
	r := newRigSQLite(t)
	stale := base.Add(-8 * 24 * time.Hour)
	r.insertReleasedClaim("released.example.com", "idp-1", "acme", "t", false, stale, stale)
	r.insertClaim("stale.example.com", "idp-1", "acme", "t", false, stale)

	if err := r.p.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	var domains []string
	if err := r.h.Table(domainTable).Order("domain ASC").Pluck("domain", &domains).Error; err != nil {
		t.Fatalf("reading the claims: %v", err)
	}
	if len(domains) != 1 || domains[0] != "released.example.com" {
		t.Errorf("after the sweep the claims are %v, want only the released one", domains)
	}
}

// TestAReleasedDomainCanBeVerifiedByAnotherProvider checks the rebuilt index: a released domain is free, and a second unreleased verification is still refused.
func TestAReleasedDomainCanBeVerifiedByAnotherProvider(t *testing.T) {
	run := func(t *testing.T, database db.Database, _ string) {
		r := newRig(t, database)
		ctx := context.Background()
		r.verified("acme", "first", "example.com")
		if after := r.release(t, "acme"); after != nil {
			if err := after(ctx); err != nil {
				t.Fatalf("the release's after: %v", err)
			}
		}

		second := r.putOIDC("globex", "second")
		token, err := r.p.ClaimDomain(ctx, second.ID, "example.com")
		if err != nil {
			t.Fatalf("ClaimDomain of the released domain: %v", err)
		}
		r.publishTXT("example.com", token)
		if err := r.p.VerifyDomain(ctx, second.ID, "example.com"); err != nil {
			t.Fatalf("VerifyDomain of the released domain: %v", err)
		}

		third := r.putOIDC("initech", "third")
		thirdToken := "third-token"
		if err := r.h.Exec("INSERT INTO "+domainTable+
			" (domain, idp_id, tenant_id, verify_token, verified_at, created_at) VALUES (?, ?, ?, ?, NULL, ?)",
			"example.com", third.ID, "initech", thirdToken, clock.UTC(base)).Error; err != nil {
			t.Fatalf("seeding a competing claim: %v", err)
		}
		r.txt[txtName("example.com")] = []string{"speed-authn=" + token, "speed-authn=" + thirdToken}
		if err := r.p.VerifyDomain(ctx, third.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimed) {
			t.Errorf("a second unreleased verification returned %v, want ErrDomainClaimed", err)
		}
	}
	forEachDialect(t, run)
}

// TestTheRebuiltIndexStillRefusesADuplicateAfterUpgradingFrom0002 checks the upgrade to 0003 over a database that already held a provider and a verified claim.
func TestTheRebuiltIndexStillRefusesADuplicateAfterUpgradingFrom0002(t *testing.T) {
	for _, d := range dialects {
		t.Run(d.name, func(t *testing.T) {
			database := d.open(t)
			handle := database.DB().Session(&gorm.Session{Logger: logger.Discard})
			applyMigrationsThrough(t, handle, d.name, "0002")
			r := newRig(t, database)
			ctx := context.Background()

			if err := r.h.Exec("INSERT INTO "+idpTable+
				" (id, tenant_id, protocol, name, status, provisioning, config, created_at, updated_at) "+
				"VALUES (?, ?, 'oidc', 'first', 1, 'jit', '{}', ?, ?)",
				"first-idp", "acme", clock.UTC(base), clock.UTC(base)).Error; err != nil {
				t.Fatalf("seeding a provider under 0002: %v", err)
			}
			if err := r.h.Exec("INSERT INTO "+domainTable+
				" (domain, idp_id, tenant_id, verify_token, verified_at, created_at) VALUES (?, ?, ?, ?, ?, ?)",
				"example.com", "first-idp", "acme", "first-token", clock.UTC(base), clock.UTC(base)).Error; err != nil {
				t.Fatalf("seeding a verified claim under 0002: %v", err)
			}
			applyMigration(t, r.h, d.name, "0003_authn_idp_domains_released.sql")

			if got := r.providerReleasedAt("first-idp"); got != nil {
				t.Errorf("the upgraded provider has released_at %v, want none", got)
			}
			if _, err := r.p.ClaimDomain(ctx, "first-idp", "another.example.com"); err != nil {
				t.Errorf("ClaimDomain after the upgrade: %v", err)
			}

			second := r.putOIDC("globex", "second")
			token := "second-token"
			if err := r.h.Exec("INSERT INTO "+domainTable+
				" (domain, idp_id, tenant_id, verify_token, verified_at, created_at) VALUES (?, ?, ?, ?, NULL, ?)",
				"example.com", second.ID, "globex", token, clock.UTC(base)).Error; err != nil {
				t.Fatalf("seeding a competing claim: %v", err)
			}
			r.publishTXT("example.com", token)
			if err := r.p.VerifyDomain(ctx, second.ID, "example.com"); !errors.Is(err, authn.ErrDomainClaimed) {
				t.Errorf("a second unreleased verification returned %v, want ErrDomainClaimed", err)
			}
		})
	}
}

func applyMigrationsThrough(t *testing.T, h *gorm.DB, dialect, through string) {
	t.Helper()
	entries, err := fs.ReadDir(migrationsFS, dialect)
	if err != nil {
		t.Fatalf("listing the %s migrations: %v", dialect, err)
	}
	for _, entry := range entries {
		if entry.Name()[:4] > through {
			break
		}
		applyMigration(t, h, dialect, entry.Name())
	}
}

func applyMigration(t *testing.T, h *gorm.DB, dialect, name string) {
	t.Helper()
	sql, err := fs.ReadFile(migrationsFS, dialect+"/"+name)
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	for _, statement := range splitStatements(string(sql)) {
		if err := h.Exec(statement).Error; err != nil {
			t.Fatalf("applying %s: %v", name, err)
		}
	}
}
