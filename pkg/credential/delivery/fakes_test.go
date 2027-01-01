package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

// The doubles below run the function field of a method when one is set.
// Otherwise they answer only what the real implementation could answer in the
// state the double holds: a holder, alias or credential the double has not
// registered is not found, the doubles of package credential's interfaces
// refuse a context without a tenant, the converger and the leaser refuse one
// and an environment without a plan row, a lease is lost once released, an
// unscripted ssh-agent answer is the agent's failure reply, and a carrier
// cannot write into an environment that is not running. Where a method
// answers zero values and nil, its double's godoc says why the real
// implementation answers them too. Every call is recorded before the function
// field runs. The function fields and the plain fields are set before a double
// is shared between goroutines; the calls, the setters and the recorded state
// are safe for concurrent use.

// fakeCalls is the call record of one method of a double. It is safe for
// concurrent use.
type fakeCalls[T any] struct {
	mu   sync.Mutex
	list []T
}

func (c *fakeCalls[T]) record(call T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, call)
}

// all returns a copy of the calls in the order they were made.
func (c *fakeCalls[T]) all() []T {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list)
}

// count returns how many calls were made.
func (c *fakeCalls[T]) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.list)
}

// ctxTenant returns the tenant ctx carries, empty when it carries none.
func ctxTenant(ctx context.Context) string {
	id, _ := tenant.FromContext(ctx)
	return string(id)
}

// fakeTenant returns the tenant ctx carries, and an error wrapping
// credential.ErrNotFound when it carries none, as every method of package
// credential's interfaces answers.
func fakeTenant(ctx context.Context) (string, error) {
	id, ok := tenant.FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("%w: the context carries no tenant", credential.ErrNotFound)
	}
	return string(id), nil
}

// fakeCrossTenant reports whether ctx, which carries no tenant, is marked by
// tenant.CrossTenant. The mark is not exported, so the tenant filter of scope
// judges it on a statement that reads nothing: the filter passes a marked
// context and refuses an unmarked one. The refusal is the expected answer, so
// the statement runs without a logger. A nil scope cannot tell and answers
// false.
func fakeCrossTenant(ctx context.Context, scope *gorm.DB) (bool, error) {
	if scope == nil {
		return false, nil
	}
	var n int64
	err := scope.Session(&gorm.Session{NewDB: true, Logger: logger.Discard}).WithContext(ctx).
		Model(&planRow{}).Where("1 = 0").Count(&n).Error
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, tenant.ErrNoTenantInContext):
		return false, nil
	default:
		return false, err
	}
}

// fakeTunables answers each setting with the field of the same name and
// records the name of each method called. A field left zero answers the
// declared default, as the real tunables do for a value outside its domain;
// HelperRetry is the exception, since its domain holds zero. newFakeTunables
// fills in working values that are not the defaults.
type fakeTunables struct {
	ConvergeInterval time.Duration
	LeaseDuration    time.Duration
	HelperRetry      time.Duration
	LivenessInterval time.Duration
	WriteTimeout     time.Duration

	// calls holds the name of each method called.
	calls fakeCalls[string]
}

var _ tunables = (*fakeTunables)(nil)

// newFakeTunables returns a fakeTunables with working values that are not the
// declared defaults.
func newFakeTunables() *fakeTunables {
	return &fakeTunables{
		ConvergeInterval: 45 * time.Second,
		LeaseDuration:    2 * time.Minute,
		HelperRetry:      7 * time.Minute,
		LivenessInterval: 90 * time.Second,
		WriteTimeout:     20 * time.Second,
	}
}

func (f *fakeTunables) convergeInterval(context.Context) time.Duration {
	f.calls.record("convergeInterval")
	return cmp.Or(f.ConvergeInterval, settingDefaults.ConvergeInterval)
}

func (f *fakeTunables) leaseDuration(context.Context) time.Duration {
	f.calls.record("leaseDuration")
	return cmp.Or(f.LeaseDuration, settingDefaults.LeaseDuration)
}

func (f *fakeTunables) helperRetry(context.Context) time.Duration {
	f.calls.record("helperRetry")
	return f.HelperRetry
}

func (f *fakeTunables) livenessInterval(context.Context) time.Duration {
	f.calls.record("livenessInterval")
	return cmp.Or(f.LivenessInterval, settingDefaults.LivenessInterval)
}

func (f *fakeTunables) writeTimeout(context.Context) time.Duration {
	f.calls.record("writeTimeout")
	return cmp.Or(f.WriteTimeout, settingDefaults.WriteTimeout)
}

// fakeAlias is what a fakeUses answers for one alias when no function field
// answers instead. State is what Snapshot reports for the alias.
type fakeAlias struct {
	State        credential.UseState
	Value        credential.Value
	ValueErr     error
	Directory    credential.DirRef
	DirectoryErr error
	Keys         []credential.PublicKey
	KeysErr      error
	Signature    []byte
	SignErr      error
}

// fakePreviewCall is one Preview call of a fakeUses.
type fakePreviewCall struct {
	Options credential.HoldOptions
	Uses    map[string]credential.Use
}

// fakeHoldCall is one Hold call of a fakeUses.
type fakeHoldCall struct {
	Holder  credential.Holder
	Options credential.HoldOptions
	Uses    map[string]credential.Use
}

// fakeAliasCall is one call of a fakeUses method that names a holder and an
// alias.
type fakeAliasCall struct {
	Holder credential.Holder
	Alias  string
}

// fakeSignCall is one Sign call of a fakeUses.
type fakeSignCall struct {
	Holder  credential.Holder
	Alias   string
	Request credential.SignRequest
}

// fakeSequencesCall is one Sequences call of a fakeUses.
type fakeSequencesCall struct {
	Kind  string
	After credential.Cursor
	Limit int
}

// fakeUses is a credential.Uses double. A method without a function field
// answers from the holder table, which setAlias fills, and the change sequence
// setSequence sets. Every holder belongs to a tenant, and a method sees only
// the holders of the tenant of ctx:
//   - Every method answers an error wrapping credential.ErrNotFound when ctx
//     carries no tenant, Sequences under tenant.CrossTenant excepted, and then
//     changes nothing.
//   - Value, Directory, Keys and Sign answer the entry of the alias, and an
//     error wrapping credential.ErrNotFound for a holder or an alias the table
//     does not hold; Sign then answers no signature. Sign answers an error
//     wrapping credential.ErrUnknownKey for an entry that sets neither
//     Signature nor SignErr: the entry holds no key to sign with.
//   - Snapshot reports the sequence with the State of each entry of the holder
//     and Refresh answers nil; both answer an error wrapping
//     credential.ErrNotFound for a holder the table does not hold.
//   - Hold registers the holder, keeping its entries, and Release withdraws it
//     with its entries. Both answer nil, as the real ones do for a set they
//     accept and for a holder that may or may not exist.
//   - Sequences pages through the holders of the kind ordered by tenant then
//     ID, each with its own tenant and the sequence: those of the tenant of
//     ctx, or of every tenant under tenant.CrossTenant, which Scope tells
//     apart from a context without a tenant. As the real one does, a page with
//     holders carries a cursor naming its last holder, the last page included,
//     and the page past the last holder is empty and carries the cursor it was
//     given.
//   - Preview answers no directories and nil, as the real one does for uses
//     that name no directory credential; a test whose uses name one scripts
//     previewFn.
type fakeUses struct {
	previewFn   func(ctx context.Context, o credential.HoldOptions, uses map[string]credential.Use) (map[string]credential.DirRef, error)
	holdFn      func(ctx context.Context, h credential.Holder, o credential.HoldOptions, uses map[string]credential.Use) error
	valueFn     func(ctx context.Context, h credential.Holder, alias string) (credential.Value, error)
	refreshFn   func(ctx context.Context, h credential.Holder) error
	snapshotFn  func(ctx context.Context, h credential.Holder) (credential.Snapshot, error)
	directoryFn func(ctx context.Context, h credential.Holder, alias string) (credential.DirRef, error)
	releaseFn   func(ctx context.Context, h credential.Holder) error
	sequencesFn func(ctx context.Context, kind string, after credential.Cursor, limit int) ([]credential.HolderSequence, credential.Cursor, error)
	keysFn      func(ctx context.Context, h credential.Holder, alias string) ([]credential.PublicKey, error)
	signFn      func(ctx context.Context, h credential.Holder, alias string, r credential.SignRequest) ([]byte, error)

	previewCalls   fakeCalls[fakePreviewCall]
	holdCalls      fakeCalls[fakeHoldCall]
	valueCalls     fakeCalls[fakeAliasCall]
	refreshCalls   fakeCalls[credential.Holder]
	snapshotCalls  fakeCalls[credential.Holder]
	directoryCalls fakeCalls[fakeAliasCall]
	releaseCalls   fakeCalls[credential.Holder]
	sequencesCalls fakeCalls[fakeSequencesCall]
	keysCalls      fakeCalls[fakeAliasCall]
	signCalls      fakeCalls[fakeSignCall]

	// Scope is the database whose tenant filter tells a context marked by
	// tenant.CrossTenant from one without a tenant; nil means Sequences
	// refuses both.
	Scope *gorm.DB

	mu sync.Mutex
	// holders maps each registered holder to its entries by alias.
	holders  map[fakeHolderKey]map[string]fakeAlias
	sequence int64
}

// fakeHolderKey names a holder of a fakeUses within its tenant.
type fakeHolderKey struct {
	Tenant string
	Holder credential.Holder
}

var _ credential.Uses = (*fakeUses)(nil)

// setAlias registers h in the tenant tenantID and sets what the double answers
// for its alias.
func (u *fakeUses) setAlias(tenantID string, h credential.Holder, alias string, a fakeAlias) {
	u.mu.Lock()
	defer u.mu.Unlock()
	k := fakeHolderKey{Tenant: tenantID, Holder: h}
	u.registerLocked(k)
	u.holders[k][alias] = a
}

// registerLocked registers the holder k names, keeping its entries. u.mu is
// held.
func (u *fakeUses) registerLocked(k fakeHolderKey) {
	if u.holders == nil {
		u.holders = map[fakeHolderKey]map[string]fakeAlias{}
	}
	if u.holders[k] == nil {
		u.holders[k] = map[string]fakeAlias{}
	}
}

// holderKey names h within the tenant of ctx, and answers an error wrapping
// credential.ErrNotFound when ctx carries no tenant.
func holderKey(ctx context.Context, h credential.Holder) (fakeHolderKey, error) {
	tenantID, err := fakeTenant(ctx)
	if err != nil {
		return fakeHolderKey{}, err
	}
	return fakeHolderKey{Tenant: tenantID, Holder: h}, nil
}

// setSequence sets the change sequence Snapshot reports.
func (u *fakeUses) setSequence(n int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sequence = n
}

// entry returns the entry of h's alias in the tenant of ctx, and an error
// wrapping credential.ErrNotFound when ctx carries no tenant or the table holds
// no such holder or alias.
func (u *fakeUses) entry(ctx context.Context, h credential.Holder, alias string) (fakeAlias, error) {
	k, err := holderKey(ctx, h)
	if err != nil {
		return fakeAlias{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err = u.heldLocked(k); err != nil {
		return fakeAlias{}, err
	}
	a, ok := u.holders[k][alias]
	if !ok {
		return fakeAlias{}, fmt.Errorf("%w: holder %s:%s has no alias %q", credential.ErrNotFound, h.Kind, h.ID, alias)
	}
	return a, nil
}

// heldLocked answers an error wrapping credential.ErrNotFound when the table
// holds no holder named k. u.mu is held.
func (u *fakeUses) heldLocked(k fakeHolderKey) error {
	if _, ok := u.holders[k]; !ok {
		return fmt.Errorf("%w: holder %s:%s", credential.ErrNotFound, k.Holder.Kind, k.Holder.ID)
	}
	return nil
}

func (u *fakeUses) Preview(ctx context.Context, o credential.HoldOptions, uses map[string]credential.Use) (map[string]credential.DirRef, error) {
	u.previewCalls.record(fakePreviewCall{Options: o, Uses: maps.Clone(uses)})
	if u.previewFn != nil {
		return u.previewFn(ctx, o, uses)
	}
	if _, err := fakeTenant(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

func (u *fakeUses) Hold(ctx context.Context, h credential.Holder, o credential.HoldOptions, uses map[string]credential.Use) error {
	u.holdCalls.record(fakeHoldCall{Holder: h, Options: o, Uses: maps.Clone(uses)})
	if u.holdFn != nil {
		return u.holdFn(ctx, h, o, uses)
	}
	k, err := holderKey(ctx, h)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.registerLocked(k)
	return nil
}

func (u *fakeUses) Value(ctx context.Context, h credential.Holder, alias string) (credential.Value, error) {
	u.valueCalls.record(fakeAliasCall{Holder: h, Alias: alias})
	if u.valueFn != nil {
		return u.valueFn(ctx, h, alias)
	}
	a, err := u.entry(ctx, h, alias)
	if err != nil {
		return credential.Value{}, err
	}
	return a.Value, a.ValueErr
}

func (u *fakeUses) Refresh(ctx context.Context, h credential.Holder) error {
	u.refreshCalls.record(h)
	if u.refreshFn != nil {
		return u.refreshFn(ctx, h)
	}
	k, err := holderKey(ctx, h)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.heldLocked(k)
}

func (u *fakeUses) Snapshot(ctx context.Context, h credential.Holder) (credential.Snapshot, error) {
	u.snapshotCalls.record(h)
	if u.snapshotFn != nil {
		return u.snapshotFn(ctx, h)
	}
	k, err := holderKey(ctx, h)
	if err != nil {
		return credential.Snapshot{}, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err = u.heldLocked(k); err != nil {
		return credential.Snapshot{}, err
	}
	s := credential.Snapshot{Sequence: u.sequence}
	if aliases := u.holders[k]; len(aliases) > 0 {
		s.Uses = make(map[string]credential.UseState, len(aliases))
		for name, a := range aliases {
			s.Uses[name] = a.State
		}
	}
	return s, nil
}

func (u *fakeUses) Directory(ctx context.Context, h credential.Holder, alias string) (credential.DirRef, error) {
	u.directoryCalls.record(fakeAliasCall{Holder: h, Alias: alias})
	if u.directoryFn != nil {
		return u.directoryFn(ctx, h, alias)
	}
	a, err := u.entry(ctx, h, alias)
	if err != nil {
		return credential.DirRef{}, err
	}
	return a.Directory, a.DirectoryErr
}

func (u *fakeUses) Release(ctx context.Context, h credential.Holder) error {
	u.releaseCalls.record(h)
	if u.releaseFn != nil {
		return u.releaseFn(ctx, h)
	}
	k, err := holderKey(ctx, h)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.holders, k)
	return nil
}

func (u *fakeUses) Sequences(ctx context.Context, kind string, after credential.Cursor, limit int) ([]credential.HolderSequence, credential.Cursor, error) {
	u.sequencesCalls.record(fakeSequencesCall{Kind: kind, After: after, Limit: limit})
	if u.sequencesFn != nil {
		return u.sequencesFn(ctx, kind, after, limit)
	}
	tenantID, err := fakeTenant(ctx)
	cross := false
	if err != nil {
		var probeErr error
		if cross, probeErr = fakeCrossTenant(ctx, u.Scope); probeErr != nil {
			return nil, "", probeErr
		}
		if !cross {
			return nil, "", err
		}
	}
	afterTenant, afterID, _ := strings.Cut(string(after), " ")
	u.mu.Lock()
	defer u.mu.Unlock()
	var page []credential.HolderSequence
	for k := range u.holders {
		if k.Holder.Kind != kind || !cross && k.Tenant != tenantID {
			continue
		}
		if cmp.Or(strings.Compare(k.Tenant, afterTenant), strings.Compare(k.Holder.ID, afterID)) > 0 {
			page = append(page, credential.HolderSequence{Tenant: k.Tenant, Holder: k.Holder, Sequence: u.sequence})
		}
	}
	slices.SortFunc(page, func(a, b credential.HolderSequence) int {
		return cmp.Or(strings.Compare(a.Tenant, b.Tenant), strings.Compare(a.Holder.ID, b.Holder.ID))
	})
	if limit > 0 && len(page) > limit {
		page = page[:limit]
	}
	if len(page) == 0 {
		return page, after, nil
	}
	last := page[len(page)-1]
	// A tenant identifier holds no blank, so the cursor splits back at the
	// first one.
	return page, credential.Cursor(last.Tenant + " " + last.Holder.ID), nil
}

func (u *fakeUses) Keys(ctx context.Context, h credential.Holder, alias string) ([]credential.PublicKey, error) {
	u.keysCalls.record(fakeAliasCall{Holder: h, Alias: alias})
	if u.keysFn != nil {
		return u.keysFn(ctx, h, alias)
	}
	a, err := u.entry(ctx, h, alias)
	if err != nil {
		return nil, err
	}
	return a.Keys, a.KeysErr
}

// Sign records a copy of r, so a later change to its slices does not alter the
// record.
func (u *fakeUses) Sign(ctx context.Context, h credential.Holder, alias string, r credential.SignRequest) ([]byte, error) {
	u.signCalls.record(fakeSignCall{Holder: h, Alias: alias, Request: cloneSignRequest(r)})
	if u.signFn != nil {
		return u.signFn(ctx, h, alias, r)
	}
	a, err := u.entry(ctx, h, alias)
	if err != nil {
		return nil, err
	}
	if a.Signature == nil && a.SignErr == nil {
		return nil, fmt.Errorf("%w: holder %s:%s alias %q holds no key to sign with", credential.ErrUnknownKey, h.Kind, h.ID, alias)
	}
	return a.Signature, a.SignErr
}

func cloneSignRequest(r credential.SignRequest) credential.SignRequest {
	r.Key = slices.Clone(r.Key)
	r.Data = slices.Clone(r.Data)
	r.HostKey = slices.Clone(r.HostKey)
	return r
}

// fakeCredentials is a credential.Credentials double of which the delivery
// layer reads Kinds and Get; only those two record their calls. Without a
// function field:
//   - Every method answers an error wrapping credential.ErrNotFound when ctx
//     carries no tenant, and then changes nothing.
//   - Kinds answers no kinds and nil, as the real one does when no enabled
//     module declares a kind.
//   - Get answers the credential setCredential registered under the ID, and an
//     error wrapping credential.ErrNotFound for an ID nothing was registered
//     under.
//   - Replace, Update, Disable, Enable, Holders and Delete answer the same
//     error for such an ID. For a registered credential Replace raises the
//     version and makes it valid, Update applies the patch, and both keep and
//     answer the result; Disable and Enable answer nil, Holders answers no
//     holders and nil, and Delete removes the credential and answers nil.
//   - Create answers an error wrapping credential.ErrUnknownKind: the double
//     declares no kind to create under, whatever kindsFn answers.
//   - List answers the registered credentials that match the query, ordered
//     by ID, and nil when none does.
type fakeCredentials struct {
	kindsFn func(ctx context.Context) ([]credential.KindInfo, error)
	getFn   func(ctx context.Context, id string) (credential.Credential, error)

	kindsCalls fakeCalls[struct{}]
	getCalls   fakeCalls[string]

	mu sync.Mutex
	// registered maps the ID of each registered credential to it.
	registered map[string]credential.Credential
}

var _ credential.Credentials = (*fakeCredentials)(nil)

// setCredential registers cred under its ID, replacing what was registered
// there.
func (c *fakeCredentials) setCredential(cred credential.Credential) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.registered == nil {
		c.registered = map[string]credential.Credential{}
	}
	c.registered[cred.ID] = cred
}

// lookupLocked returns the credential registered under id, and an error
// wrapping credential.ErrNotFound when there is none. c.mu is held.
func (c *fakeCredentials) lookupLocked(id string) (credential.Credential, error) {
	cred, ok := c.registered[id]
	if !ok {
		return credential.Credential{}, fmt.Errorf("%w: credential %q", credential.ErrNotFound, id)
	}
	return cred, nil
}

func (c *fakeCredentials) Kinds(ctx context.Context) ([]credential.KindInfo, error) {
	c.kindsCalls.record(struct{}{})
	if c.kindsFn != nil {
		return c.kindsFn(ctx)
	}
	if _, err := fakeTenant(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

func (c *fakeCredentials) Get(ctx context.Context, id string) (credential.Credential, error) {
	c.getCalls.record(id)
	if c.getFn != nil {
		return c.getFn(ctx, id)
	}
	if _, err := fakeTenant(ctx); err != nil {
		return credential.Credential{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lookupLocked(id)
}

func (*fakeCredentials) Create(ctx context.Context, s credential.Spec) (credential.Credential, error) {
	if _, err := fakeTenant(ctx); err != nil {
		return credential.Credential{}, err
	}
	return credential.Credential{}, fmt.Errorf("%w: %q", credential.ErrUnknownKind, s.Kind)
}

func (c *fakeCredentials) Replace(ctx context.Context, id string, _ map[string][]byte) (credential.Credential, error) {
	if _, err := fakeTenant(ctx); err != nil {
		return credential.Credential{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cred, err := c.lookupLocked(id)
	if err != nil {
		return credential.Credential{}, err
	}
	cred.Version++
	cred.State = credential.StateValid
	c.registered[id] = cred
	return cred, nil
}

func (c *fakeCredentials) Update(ctx context.Context, id string, p credential.Patch) (credential.Credential, error) {
	if _, err := fakeTenant(ctx); err != nil {
		return credential.Credential{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cred, err := c.lookupLocked(id)
	if err != nil {
		return credential.Credential{}, err
	}
	if p.Name != nil {
		cred.Name = *p.Name
	}
	if p.Description != nil {
		cred.Description = *p.Description
	}
	if p.Unattended != nil {
		cred.Unattended = *p.Unattended
	}
	c.registered[id] = cred
	return cred, nil
}

func (c *fakeCredentials) Disable(ctx context.Context, id string) error { return c.known(ctx, id) }

func (c *fakeCredentials) Enable(ctx context.Context, id string) error { return c.known(ctx, id) }

func (c *fakeCredentials) List(ctx context.Context, q credential.ListQuery) ([]credential.Credential, error) {
	if _, err := fakeTenant(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var list []credential.Credential
	for _, cred := range c.registered {
		if (q.Kind == "" || cred.Kind == q.Kind) && (q.Owner == nil || cred.Owner == *q.Owner) {
			list = append(list, cred)
		}
	}
	slices.SortFunc(list, func(a, b credential.Credential) int { return strings.Compare(a.ID, b.ID) })
	return list, nil
}

func (c *fakeCredentials) Holders(ctx context.Context, id string) ([]credential.Holder, error) {
	return nil, c.known(ctx, id)
}

func (c *fakeCredentials) Delete(ctx context.Context, id string, _ credential.DeleteOptions) error {
	if _, err := fakeTenant(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.lookupLocked(id); err != nil {
		return err
	}
	delete(c.registered, id)
	return nil
}

// known answers an error wrapping credential.ErrNotFound when ctx carries no
// tenant or nothing is registered under id.
func (c *fakeCredentials) known(ctx context.Context, id string) error {
	if _, err := fakeTenant(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.lookupLocked(id)
	return err
}

// fakeAuthorizer is a credential.Authorizer double of which the delivery layer
// reads Providers; only Providers records its calls. Every method answers an
// error wrapping credential.ErrNotFound when ctx carries no tenant and
// providersFn does not answer instead. Otherwise, without a function field
// Providers answers no providers and nil, as the real one does when none is
// configured. The double holds no provider and no session: Begin answers an
// error wrapping credential.ErrInvalidSpec, whatever providersFn answers, and
// Complete, Poll, Session and Cancel answer an error wrapping
// credential.ErrNotFound.
type fakeAuthorizer struct {
	providersFn func(ctx context.Context) ([]string, error)

	providersCalls fakeCalls[struct{}]
}

var _ credential.Authorizer = (*fakeAuthorizer)(nil)

func (a *fakeAuthorizer) Providers(ctx context.Context) ([]string, error) {
	a.providersCalls.record(struct{}{})
	if a.providersFn != nil {
		return a.providersFn(ctx)
	}
	if _, err := fakeTenant(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

func (*fakeAuthorizer) Begin(ctx context.Context, r credential.AuthRequest) (credential.AuthSession, error) {
	if _, err := fakeTenant(ctx); err != nil {
		return credential.AuthSession{}, err
	}
	return credential.AuthSession{}, fmt.Errorf("%w: provider %q is not configured", credential.ErrInvalidSpec, r.Provider)
}

func (*fakeAuthorizer) Complete(_ context.Context, _ credential.Owner, state, _ string) (credential.Credential, error) {
	return credential.Credential{}, fakeNoSession(state)
}

func (*fakeAuthorizer) Poll(_ context.Context, id string) (credential.AuthSession, error) {
	return credential.AuthSession{}, fakeNoSession(id)
}

func (*fakeAuthorizer) Session(_ context.Context, id string) (credential.AuthSession, error) {
	return credential.AuthSession{}, fakeNoSession(id)
}

func (*fakeAuthorizer) Cancel(_ context.Context, id string) error { return fakeNoSession(id) }

// fakeNoSession is what fakeAuthorizer answers for a session it does not hold.
func fakeNoSession(ref string) error {
	return fmt.Errorf("%w: authorization session %q", credential.ErrNotFound, ref)
}

// What a carrier made by newFakeCarrier has and answers unless changed.
const (
	fakeCarrierKind    = "fake"
	fakeCarrierRoot    = "/srv/fake-env"
	fakeCarrierAddress = "/srv/fake-env/run/agent.sock"
	fakeCarrierChannel = "fake-channel"
)

// fakeWriteCall is one WriteFile call of a fakeCarrier.
type fakeWriteCall struct {
	ID      string
	Path    string
	Mode    fs.FileMode
	Content []byte
}

// fakeRemoveCall is one RemoveFile call of a fakeCarrier.
type fakeRemoveCall struct {
	ID   string
	Path string
}

// fakeDeclareDirCall is one DeclareDir call of a fakeCarrier.
type fakeDeclareDirCall struct {
	Ref    credential.DirRef
	Target string
}

// fakeDirCall is one CheckDir or PlaceDir call of a fakeCarrier.
type fakeDirCall struct {
	ID     string
	Ref    credential.DirRef
	Target string
}

// fakeUnplaceDirCall is one UnplaceDir call of a fakeCarrier.
type fakeUnplaceDirCall struct {
	ID     string
	Target string
}

// fakeSocketCall is one SocketAddress, PlaceSocket or RemoveSocket call of a
// fakeCarrier.
type fakeSocketCall struct {
	ID     string
	Helper HelperTarget
}

// fakeCarrier is a Carrier double whose every ID names an existing
// environment, described by Info; build one with newFakeCarrier. Without a
// function field:
//   - Stat answers Info, SocketAddress answers Address and HelperChannel
//     answers a copy of Channel, each with nil.
//   - WriteFile, RemoveFile, PlaceDir and UnplaceDir answer nil while
//     Info.Running is set, as the real ones do after a write that succeeds,
//     and an error wrapping ErrNotRunning otherwise.
//   - PlaceSocket and RemoveSocket answer nil whether or not the environment
//     is running: neither writes into it, and RemoveSocket succeeds when
//     there is nothing to remove.
//   - DeclareDir answers nil and nil, as the real one does when the
//     environment needs nothing at creation, and CheckDir answers nil, as the
//     real one does when the environment can take the directory.
//
// Kind answers the kind it was made with and records nothing.
type fakeCarrier struct {
	kind string
	// Info is what Stat answers, Address what SocketAddress answers and
	// Channel what HelperChannel answers when their function field is not set.
	Info    CarrierInfo
	Address string
	Channel []byte

	statFn          func(ctx context.Context, id string) (CarrierInfo, error)
	writeFileFn     func(ctx context.Context, id, path string, mode fs.FileMode, content []byte) error
	removeFileFn    func(ctx context.Context, id, path string) error
	declareDirFn    func(ctx context.Context, ref credential.DirRef, target string) (any, error)
	checkDirFn      func(ctx context.Context, id string, ref credential.DirRef, target string) error
	placeDirFn      func(ctx context.Context, id string, ref credential.DirRef, target string) error
	unplaceDirFn    func(ctx context.Context, id string, target string) error
	socketAddressFn func(ctx context.Context, id string, helper HelperTarget) (string, error)
	placeSocketFn   func(ctx context.Context, id string, helper HelperTarget) error
	removeSocketFn  func(ctx context.Context, id string, helper HelperTarget) error
	helperChannelFn func(ctx context.Context, id string) ([]byte, error)

	statCalls          fakeCalls[string]
	writeFileCalls     fakeCalls[fakeWriteCall]
	removeFileCalls    fakeCalls[fakeRemoveCall]
	declareDirCalls    fakeCalls[fakeDeclareDirCall]
	checkDirCalls      fakeCalls[fakeDirCall]
	placeDirCalls      fakeCalls[fakeDirCall]
	unplaceDirCalls    fakeCalls[fakeUnplaceDirCall]
	socketAddressCalls fakeCalls[fakeSocketCall]
	placeSocketCalls   fakeCalls[fakeSocketCall]
	removeSocketCalls  fakeCalls[fakeSocketCall]
	helperChannelCalls fakeCalls[string]
}

var _ Carrier = (*fakeCarrier)(nil)

// newFakeCarrier returns a carrier of the given kind, fakeCarrierKind when kind
// is empty, whose environments are running under fakeCarrierRoot, with
// fakeCarrierAddress as the socket address and fakeCarrierChannel as the
// helper channel.
func newFakeCarrier(kind string) *fakeCarrier {
	if kind == "" {
		kind = fakeCarrierKind
	}
	return &fakeCarrier{
		kind:    kind,
		Info:    CarrierInfo{Running: true, Root: fakeCarrierRoot},
		Address: fakeCarrierAddress,
		Channel: []byte(fakeCarrierChannel),
	}
}

func (c *fakeCarrier) Kind() string { return c.kind }

// writable answers an error wrapping ErrNotRunning unless Info.Running is set.
func (c *fakeCarrier) writable(id string) error {
	if !c.Info.Running {
		return fmt.Errorf("%w: environment %s:%s", ErrNotRunning, c.kind, id)
	}
	return nil
}

func (c *fakeCarrier) Stat(ctx context.Context, id string) (CarrierInfo, error) {
	c.statCalls.record(id)
	if c.statFn == nil {
		return c.Info, nil
	}
	return c.statFn(ctx, id)
}

// WriteFile records a copy of content, so a later change to the slice does not
// alter the record.
func (c *fakeCarrier) WriteFile(ctx context.Context, id, path string, mode fs.FileMode, content []byte) error {
	c.writeFileCalls.record(fakeWriteCall{ID: id, Path: path, Mode: mode, Content: slices.Clone(content)})
	if c.writeFileFn == nil {
		return c.writable(id)
	}
	return c.writeFileFn(ctx, id, path, mode, content)
}

func (c *fakeCarrier) RemoveFile(ctx context.Context, id, path string) error {
	c.removeFileCalls.record(fakeRemoveCall{ID: id, Path: path})
	if c.removeFileFn == nil {
		return c.writable(id)
	}
	return c.removeFileFn(ctx, id, path)
}

func (c *fakeCarrier) DeclareDir(ctx context.Context, ref credential.DirRef, target string) (any, error) {
	c.declareDirCalls.record(fakeDeclareDirCall{Ref: ref, Target: target})
	if c.declareDirFn == nil {
		return nil, nil
	}
	return c.declareDirFn(ctx, ref, target)
}

func (c *fakeCarrier) CheckDir(ctx context.Context, id string, ref credential.DirRef, target string) error {
	c.checkDirCalls.record(fakeDirCall{ID: id, Ref: ref, Target: target})
	if c.checkDirFn == nil {
		return nil
	}
	return c.checkDirFn(ctx, id, ref, target)
}

func (c *fakeCarrier) PlaceDir(ctx context.Context, id string, ref credential.DirRef, target string) error {
	c.placeDirCalls.record(fakeDirCall{ID: id, Ref: ref, Target: target})
	if c.placeDirFn == nil {
		return c.writable(id)
	}
	return c.placeDirFn(ctx, id, ref, target)
}

func (c *fakeCarrier) UnplaceDir(ctx context.Context, id string, target string) error {
	c.unplaceDirCalls.record(fakeUnplaceDirCall{ID: id, Target: target})
	if c.unplaceDirFn == nil {
		return c.writable(id)
	}
	return c.unplaceDirFn(ctx, id, target)
}

func (c *fakeCarrier) SocketAddress(ctx context.Context, id string, helper HelperTarget) (string, error) {
	c.socketAddressCalls.record(fakeSocketCall{ID: id, Helper: helper})
	if c.socketAddressFn == nil {
		return c.Address, nil
	}
	return c.socketAddressFn(ctx, id, helper)
}

func (c *fakeCarrier) PlaceSocket(ctx context.Context, id string, helper HelperTarget) error {
	c.placeSocketCalls.record(fakeSocketCall{ID: id, Helper: helper})
	if c.placeSocketFn == nil {
		return nil
	}
	return c.placeSocketFn(ctx, id, helper)
}

func (c *fakeCarrier) RemoveSocket(ctx context.Context, id string, helper HelperTarget) error {
	c.removeSocketCalls.record(fakeSocketCall{ID: id, Helper: helper})
	if c.removeSocketFn == nil {
		return nil
	}
	return c.removeSocketFn(ctx, id, helper)
}

func (c *fakeCarrier) HelperChannel(ctx context.Context, id string) ([]byte, error) {
	c.helperChannelCalls.record(id)
	if c.helperChannelFn == nil {
		return slices.Clone(c.Channel), nil
	}
	return c.helperChannelFn(ctx, id)
}

// fakeConvergeCall is one converge call of a fakeConverger. Tenant is the
// tenant of the call's context.
type fakeConvergeCall struct {
	Tenant string
	Env    Environment
	FG     bool
}

// fakeConverger is a converger double. Unscripted, it answers an error
// wrapping ErrNotFound when ctx carries no tenant and, when Plans is set, when
// the tenant has no plan row for env; otherwise it answers nil, as the real
// one does after a convergence that succeeds.
type fakeConverger struct {
	convergeFn func(ctx context.Context, env Environment, fg bool) error

	// Plans is the database whose plan rows the double looks the environment
	// up in; nil means every environment of a tenant has one.
	Plans *gorm.DB

	convergeCalls fakeCalls[fakeConvergeCall]
}

var _ converger = (*fakeConverger)(nil)

func (c *fakeConverger) converge(ctx context.Context, env Environment, fg bool) error {
	c.convergeCalls.record(fakeConvergeCall{Tenant: ctxTenant(ctx), Env: env, FG: fg})
	if c.convergeFn != nil {
		return c.convergeFn(ctx, env, fg)
	}
	return fakePlanned(ctx, c.Plans, env)
}

// fakePlanned answers an error wrapping ErrNotFound when ctx carries no tenant
// or, when plans is not nil, when the tenant has no plan row for env in plans.
func fakePlanned(ctx context.Context, plans *gorm.DB, env Environment) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if plans == nil {
		return nil
	}
	var rows int64
	if err = plans.WithContext(ctx).Model(&planRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, env.Kind, env.ID).Count(&rows).Error; err != nil {
		return err
	}
	if rows == 0 {
		return fmt.Errorf("%w: %s:%s has no plan row", ErrNotFound, env.Kind, env.ID)
	}
	return nil
}

// fakeAcquireCall is one acquire call of a fakeLeaser. Tenant is the tenant of
// the call's context.
type fakeAcquireCall struct {
	Tenant string
	Env    Environment
	FG     bool
}

// fakeLeaser is a leaser double. A call that acquireFn does not answer
// follows the fields, in this order:
//   - AcquireErr is answered when set.
//   - A ctx without a tenant answers an error wrapping ErrNotFound, and so
//     does an environment the tenant has no plan row for in Plans, when Plans
//     is set.
//   - Unavailable makes the lease impossible to take: a background call
//     answers (nil, nil), a foreground call waits until ctx ends and answers
//     its error.
//   - Otherwise the call hands out a new fakeLease, listed by handed, which
//     is already lost when LoseOnAcquire is set and whose check answers
//     CheckErr while it is held.
//
// A leaser that answers nothing for an environment would crash the caller
// that expects a lease, so the unscripted answer for a planned environment is
// a held lease rather than the zero value.
type fakeLeaser struct {
	acquireFn func(ctx context.Context, env Environment, fg bool) (heldLease, error)

	AcquireErr error
	// Plans is the database whose plan rows the double looks the environment
	// up in; nil means every environment of a tenant has one.
	Plans         *gorm.DB
	Unavailable   bool
	LoseOnAcquire bool
	CheckErr      error

	acquireCalls fakeCalls[fakeAcquireCall]

	mu     sync.Mutex
	leases []*fakeLease
}

var _ leaser = (*fakeLeaser)(nil)

func (l *fakeLeaser) acquire(ctx context.Context, env Environment, fg bool) (heldLease, error) {
	l.acquireCalls.record(fakeAcquireCall{Tenant: ctxTenant(ctx), Env: env, FG: fg})
	if l.acquireFn != nil {
		return l.acquireFn(ctx, env, fg)
	}
	if l.AcquireErr != nil {
		return nil, l.AcquireErr
	}
	if err := fakePlanned(ctx, l.Plans, env); err != nil {
		return nil, err
	}
	if l.Unavailable {
		if !fg {
			return nil, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	lease := newFakeLease(ctx)
	if l.CheckErr != nil {
		lease.failChecks(l.CheckErr)
	}
	if l.LoseOnAcquire {
		lease.lose()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.leases = append(l.leases, lease)
	return lease, nil
}

// handed returns the leases the double handed out, in the order it did.
func (l *fakeLeaser) handed() []*fakeLease {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.leases)
}

// fakeLease is a heldLease double. Its context ends when the lease is lost or
// released, but not when the context it was taken with ends. check answers
// errLeaseLost once the lease is lost or released, then the error failChecks
// set, then nil, as the real one does while the token is still the lease's;
// checkFn answers instead when it is set.
type fakeLease struct {
	checkFn   func(tx *gorm.DB) error
	releaseFn func(ctx context.Context) error

	checkCalls   fakeCalls[*gorm.DB]
	releaseCalls fakeCalls[struct{}]

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	lost     bool
	checkErr error
}

var _ heldLease = (*fakeLease)(nil)

// newFakeLease returns a held lease whose context carries the values of ctx.
func newFakeLease(ctx context.Context) *fakeLease {
	leaseCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &fakeLease{ctx: leaseCtx, cancel: cancel}
}

// lose makes the lease lost: its context ends and check answers errLeaseLost.
func (l *fakeLease) lose() {
	l.mu.Lock()
	l.lost = true
	l.mu.Unlock()
	l.cancel()
}

// failChecks makes check answer err while the lease has not been lost, without
// ending its context.
func (l *fakeLease) failChecks(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.checkErr = err
}

func (l *fakeLease) leaseContext() context.Context { return l.ctx }

func (l *fakeLease) check(tx *gorm.DB) error {
	l.checkCalls.record(tx)
	if l.checkFn != nil {
		return l.checkFn(tx)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lost {
		return errLeaseLost
	}
	return l.checkErr
}

// release ends the lease's context, after which check answers errLeaseLost,
// and may be called again. Unscripted, it answers nil, as the real one does
// once the lease is cleared or no longer the holder's.
func (l *fakeLease) release(ctx context.Context) error {
	l.releaseCalls.record(struct{}{})
	l.mu.Lock()
	l.lost = true
	l.mu.Unlock()
	l.cancel()
	if l.releaseFn == nil {
		return nil
	}
	return l.releaseFn(ctx)
}

// fakePushCall is one push call of a fakeHolderQueue.
type fakePushCall struct {
	Tenant string
	Env    Environment
}

// fakeHolderQueue is a holderQueue double that queues nothing: push only
// records, and drain finds the queue empty and answers nil, as the real one
// does when it returns with the queue empty.
type fakeHolderQueue struct {
	pushFn  func(tenant string, env Environment)
	drainFn func(ctx context.Context) error

	pushCalls  fakeCalls[fakePushCall]
	drainCalls fakeCalls[struct{}]
}

var _ holderQueue = (*fakeHolderQueue)(nil)

func (q *fakeHolderQueue) push(tenant string, env Environment) {
	q.pushCalls.record(fakePushCall{Tenant: tenant, Env: env})
	if q.pushFn != nil {
		q.pushFn(tenant, env)
	}
}

func (q *fakeHolderQueue) drain(ctx context.Context) error {
	q.drainCalls.record(struct{}{})
	if q.drainFn == nil {
		return nil
	}
	return q.drainFn(ctx)
}

// fakeAgentFailure is SSH_AGENT_FAILURE, the one-byte reply of the ssh-agent
// protocol that refuses a request.
const fakeAgentFailure byte = 5

// fakeAnswerAgentCall is one answerAgent call of a fakeAgentAnswerer.
type fakeAnswerAgentCall struct {
	Env       Environment
	Helper    HelperTarget
	Withdrawn bool
	Request   HelperRequest
}

// fakeAgentAnswerer is an agentAnswerer double. Unscripted, it answers the
// agent's failure reply, fakeAgentFailure on standard output with exit code
// zero and a nil error, whether or not the environment has been withdrawn:
// under ssh-agent a failure is carried by the reply, never by the exit code
// or the error.
type fakeAgentAnswerer struct {
	answerAgentFn func(ctx context.Context, env Environment, helper HelperTarget, withdrawn bool, r HelperRequest) (HelperReply, error)

	answerAgentCalls fakeCalls[fakeAnswerAgentCall]
}

var _ agentAnswerer = (*fakeAgentAnswerer)(nil)

// answerAgent records a copy of r, so a later change to its slices does not
// alter the record.
func (a *fakeAgentAnswerer) answerAgent(ctx context.Context, env Environment, helper HelperTarget, withdrawn bool, r HelperRequest) (HelperReply, error) {
	a.answerAgentCalls.record(fakeAnswerAgentCall{Env: env, Helper: helper, Withdrawn: withdrawn, Request: cloneHelperRequest(r)})
	if a.answerAgentFn != nil {
		return a.answerAgentFn(ctx, env, helper, withdrawn, r)
	}
	return HelperReply{Stdout: []byte{fakeAgentFailure}}, nil
}

func cloneHelperRequest(r HelperRequest) HelperRequest {
	r.Args = slices.Clone(r.Args)
	r.Stdin = slices.Clone(r.Stdin)
	r.HostKey = slices.Clone(r.HostKey)
	return r
}

// fakeAudit is an audit.Audit double that records the entries it is given and,
// unscripted, answers nil, as the real one does after a write that succeeds.
type fakeAudit struct {
	recordFn func(ctx context.Context, e audit.Entry) error

	mu      sync.Mutex
	entries []audit.Entry
}

var _ audit.Audit = (*fakeAudit)(nil)

// Record keeps a copy of e and answers what recordFn answers, nil when it is
// not set.
func (a *fakeAudit) Record(ctx context.Context, e audit.Entry) error {
	kept := e
	kept.Detail = maps.Clone(e.Detail)
	a.mu.Lock()
	a.entries = append(a.entries, kept)
	a.mu.Unlock()
	if a.recordFn == nil {
		return nil
	}
	return a.recordFn(ctx, e)
}

// taken returns a copy of the entries recorded so far, in order.
func (a *fakeAudit) taken() []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.entries)
}

// testEpoch is the instant the default manual clock of newTestDeliveries starts
// at.
var testEpoch = time.UnixMilli(tablesNow)

// testDeliveriesSetup is what the options of newTestDeliveries change.
type testDeliveriesSetup struct {
	cfg        config
	tunables   tunables
	clock      clock.Clock
	logger     *slog.Logger
	meter      metric.Meter
	carriers   []Carrier
	carriersAt bool
	uses       credential.Uses
	creds      credential.Credentials
	authorizer credential.Authorizer
	bus        event.Bus
	outbox     outbox.Outbox
	audit      audit.Audit
	auditAt    bool
	kept       map[string]bool
}

// testOption changes how newTestDeliveries builds the delivery.
type testOption func(*testDeliveriesSetup)

func withConfig(cfg config) testOption { return func(s *testDeliveriesSetup) { s.cfg = cfg } }

func withTunables(t tunables) testOption { return func(s *testDeliveriesSetup) { s.tunables = t } }

func withClock(c clock.Clock) testOption { return func(s *testDeliveriesSetup) { s.clock = c } }

func withLogger(l *slog.Logger) testOption { return func(s *testDeliveriesSetup) { s.logger = l } }

func withMeter(m metric.Meter) testOption { return func(s *testDeliveriesSetup) { s.meter = m } }

// withCarriers builds the carrier table from cs instead of the one fakeCarrier
// of the default. No carriers make an empty table.
func withCarriers(cs ...Carrier) testOption {
	return func(s *testDeliveriesSetup) {
		s.carriers = cs
		s.carriersAt = true
	}
}

func withUses(u credential.Uses) testOption { return func(s *testDeliveriesSetup) { s.uses = u } }

func withCredentials(c credential.Credentials) testOption {
	return func(s *testDeliveriesSetup) { s.creds = c }
}

func withAuthorizer(a credential.Authorizer) testOption {
	return func(s *testDeliveriesSetup) { s.authorizer = a }
}

func withBus(b event.Bus) testOption { return func(s *testDeliveriesSetup) { s.bus = b } }

func withOutbox(o outbox.Outbox) testOption { return func(s *testDeliveriesSetup) { s.outbox = o } }

// withAudit sets the audit capability; nil means the assembly has none.
func withAudit(a audit.Audit) testOption {
	return func(s *testDeliveriesSetup) {
		s.audit = a
		s.auditAt = true
	}
}

// withRealConstructors keeps what the real constructors built for the seams of
// those names, instead of replacing them with doubles. The names are
// newConverger, newLeaser, newHolderQueue and newAgentAnswerer.
func withRealConstructors(names ...string) testOption {
	return func(s *testDeliveriesSetup) {
		for _, n := range names {
			s.kept[n] = true
		}
	}
}

// testDeliveries is a deliverer built by newTestDeliveries with the doubles
// that replaced its seams and dependencies. A double is nil when an option
// kept the real constructor of its seam or supplied a value of another type.
type testDeliveries struct {
	d        *deliverer
	engine   engine
	database deliveryDatabase
	clock    clock.Clock
	// manual is nil when withClock supplied a clock that is not a
	// clocktest.Manual.
	manual     *clocktest.Manual
	tunables   *fakeTunables
	uses       *fakeUses
	creds      *fakeCredentials
	authorizer *fakeAuthorizer
	audit      *fakeAudit
	// carrier is the one carrier of the default table; it is nil when
	// withCarriers built the table.
	carrier   *fakeCarrier
	converger *fakeConverger
	leases    *fakeLeaser
	queue     *fakeHolderQueue
	agent     *fakeAgentAnswerer
	// captured is nil when withLogger supplied the logger.
	captured *capturedLog
}

// seeded returns a context that may read and write across tenants.
func (td *testDeliveries) seeded(t *testing.T) context.Context {
	t.Helper()
	return td.database.seeded(t)
}

// enter registers the tenant id and returns a context that belongs to it.
func (td *testDeliveries) enter(t *testing.T, id string) context.Context {
	t.Helper()
	return td.database.enter(t, id)
}

// seamSwap replaces one seam of a testDeliveries with a double.
type seamSwap struct {
	// constructor is the name of the constructor that builds the real seam.
	constructor string
	install     func(td *testDeliveries)
}

// seamSwaps lists the seams newTestDeliveries replaces. Nothing here names a
// placeholder type.
var seamSwaps = []seamSwap{
	{"newConverger", func(td *testDeliveries) {
		td.converger = &fakeConverger{Plans: td.d.db}
		td.d.converger = td.converger
	}},
	{"newLeaser", func(td *testDeliveries) {
		td.leases = &fakeLeaser{Plans: td.d.db}
		td.d.leases = td.leases
	}},
	{"newHolderQueue", func(td *testDeliveries) {
		td.queue = &fakeHolderQueue{}
		td.d.queue = td.queue
	}},
	{"newAgentAnswerer", func(td *testDeliveries) {
		td.agent = &fakeAgentAnswerer{}
		td.d.agent = td.agent
	}},
}

// newTestDeliveries builds a deliverer through newDelivery on a migrated
// database of the engine, then replaces its converger, leases, queue and agent
// seams with doubles and its carrier table with one holding a single
// fakeCarrier. It supplies fake tunables, uses, credentials, authorizer and
// audit and a manual clock that starts at testEpoch. The answers seam keeps its
// real implementation. The options replace what is supplied or keep a real
// constructor. Without withLogger the delivery logs into a capturedLog, which
// fails the case when it ends on a record at WARN or above the case did not
// declare with expectLogs.
func newTestDeliveries(t *testing.T, e engine, opts ...testOption) *testDeliveries {
	t.Helper()
	setup := testDeliveriesSetup{kept: map[string]bool{}}
	for _, opt := range opts {
		opt(&setup)
	}
	for name := range setup.kept {
		if !slices.ContainsFunc(seamSwaps, func(s seamSwap) bool { return s.constructor == name }) {
			t.Fatalf("withRealConstructors: %q is not the name of a seam constructor", name)
		}
	}
	var captured *capturedLog
	if setup.logger == nil {
		captured = &capturedLog{}
		setup.logger = slog.New(slog.NewJSONHandler(&captured.out, &slog.HandlerOptions{Level: slog.LevelWarn}))
		// Registered before the database opens, so it runs after the cleanups
		// that close the database and stop the loops a case starts.
		t.Cleanup(func() { captured.check(t) })
	}

	database := openDeliveryDatabase(t, e)
	txCatalog, ok := database.roster.(catalog.TxCatalog)
	if !ok {
		t.Fatalf("the roster %T does not implement catalog.TxCatalog", database.roster)
	}
	td := &testDeliveries{engine: e, database: database, captured: captured}
	if setup.clock == nil {
		setup.clock = clocktest.New(testEpoch)
	}
	td.clock = setup.clock
	td.manual, _ = setup.clock.(*clocktest.Manual)
	if setup.tunables == nil {
		setup.tunables = newFakeTunables()
	}
	td.tunables, _ = setup.tunables.(*fakeTunables)
	if setup.uses == nil {
		setup.uses = &fakeUses{Scope: database.DB()}
	}
	td.uses, _ = setup.uses.(*fakeUses)
	if setup.creds == nil {
		setup.creds = &fakeCredentials{}
	}
	td.creds, _ = setup.creds.(*fakeCredentials)
	if setup.authorizer == nil {
		setup.authorizer = &fakeAuthorizer{}
	}
	td.authorizer, _ = setup.authorizer.(*fakeAuthorizer)
	if !setup.auditAt {
		setup.audit = &fakeAudit{}
	}
	td.audit, _ = setup.audit.(*fakeAudit)

	d, err := newDelivery(deps{
		DB:          database.DB(),
		Dialect:     database.Dialect(),
		Tunables:    setup.tunables,
		Config:      setup.cfg,
		Clock:       setup.clock,
		Logger:      setup.logger,
		Meter:       setup.meter,
		Catalog:     database.roster,
		TxCatalog:   txCatalog,
		Uses:        setup.uses,
		Credentials: setup.creds,
		Authorizer:  setup.authorizer,
		Bus:         setup.bus,
		Outbox:      setup.outbox,
		Audit:       setup.audit,
	})
	if err != nil {
		t.Fatalf("building the test delivery: %v", err)
	}
	td.d = d
	for _, s := range seamSwaps {
		if !setup.kept[s.constructor] {
			s.install(td)
		}
	}
	declared := setup.carriers
	if !setup.carriersAt {
		td.carrier = newFakeCarrier("")
		declared = []Carrier{td.carrier}
	}
	table, err := newCarrierTable(declared)
	if err != nil {
		t.Fatalf("building the carrier table of the test delivery: %v", err)
	}
	d.carriers = table
	return td
}

// The messages of the delivery's warnings the cases provoke.
const (
	msgWriteFailed = "credential.delivery: a delivery could not be written into the environment"
	msgLeaseLost   = "credential.delivery: the environment lease was lost"
)

// logExpect is a record at WARN or above that a case provokes: one whose
// message is msg and that carries every field of fields with that value. why
// says what the case does to provoke it.
type logExpect struct {
	msg    string
	fields map[string]string
	why    string
}

func (e logExpect) matches(record map[string]any) bool {
	if record[slog.MessageKey] != e.msg {
		return false
	}
	for key, value := range e.fields {
		if record[key] != value {
			return false
		}
	}
	return true
}

// writeFailedLog expects the warning that the thing at path could not be
// written into convergeEnv, for cause.
func writeFailedLog(path string, cause error, why string) logExpect {
	return logExpect{msg: msgWriteFailed, why: why, fields: map[string]string{
		"kind": convergeEnv.Kind, "environment_id": convergeEnv.ID, "path": path, "cause": cause.Error(),
	}}
}

// leaseLostLog expects the warning that the lease of convergeEnv was lost.
func leaseLostLog(why string) logExpect {
	return logExpect{msg: msgLeaseLost, why: why, fields: map[string]string{
		"kind": convergeEnv.Kind, "environment_id": convergeEnv.ID,
	}}
}

// capturedLog holds, as JSON lines, the records at WARN or above of a delivery
// newTestDeliveries built without withLogger, and the records its case
// declared.
type capturedLog struct {
	out      leaseLog
	expected []logExpect
}

// check fails the case for each record that no declared record matches and for
// each declared record that matches none.
func (l *capturedLog) check(t *testing.T) {
	t.Helper()
	logged := make([]bool, len(l.expected))
	for _, line := range l.out.lines() {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Errorf("the delivery's log line %q is not JSON: %v", line, err)
			continue
		}
		matched := false
		for i, e := range l.expected {
			if e.matches(record) {
				logged[i], matched = true, true
			}
		}
		if !matched {
			t.Errorf("the delivery logged a record the case did not declare with expectLogs: %s", line)
		}
	}
	for i, e := range l.expected {
		if !logged[i] {
			t.Errorf("the delivery logged no record %q with %v, which the case provokes: %s", e.msg, e.fields, e.why)
		}
	}
}

// expectLogs declares records at WARN or above the case provokes; each must be
// logged before the case ends. It fails the case at once when withLogger
// supplied the logger, since nothing is captured then.
func (td *testDeliveries) expectLogs(t *testing.T, expected ...logExpect) {
	t.Helper()
	if td.captured == nil {
		t.Fatal("expectLogs: withLogger supplied the logger, so the delivery's log is not captured")
	}
	td.captured.expected = append(td.captured.expected, expected...)
}
