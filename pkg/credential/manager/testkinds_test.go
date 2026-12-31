package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

// The kind implementations below are what cases declare as credential kinds and
// what newTestManager puts behind the built-in kind names. Each records every
// call. Set the fields before an implementation is shared between goroutines.

// testKindsModule is the module the resources of the test kinds come from.
const testKindsModule = "credential.manager.testkinds"

// renewerResource declares a value kind whose registered fields are arbitrary
// and whose values come from r.
func renewerResource(name string, r credential.Renewer) core.Resource[credential.Kind] {
	return core.Resource[credential.Kind]{
		Module: testKindsModule,
		Value:  credential.Kind{Name: name, Form: credential.FormValue, FreeForm: true, Renewer: r},
	}
}

// dirResource declares a directory kind that d describes.
func dirResource(name string, d credential.DirKind) core.Resource[credential.Kind] {
	return core.Resource[credential.Kind]{
		Module: testKindsModule,
		Value:  credential.Kind{Name: name, Form: credential.FormDirectory, FreeForm: true, Dir: d},
	}
}

// signerResource declares a signing kind that s signs for.
func signerResource(name string, s credential.Signer) core.Resource[credential.Kind] {
	return core.Resource[credential.Kind]{
		Module: testKindsModule,
		Value:  credential.Kind{Name: name, Form: credential.FormSigning, FreeForm: true, Signer: s},
	}
}

// cloneBytesMap copies a map of byte slices, so a record does not change when
// the caller reuses what it passed.
func cloneBytesMap(in map[string][]byte) map[string][]byte {
	if in == nil {
		return nil
	}
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

// renewOutcome is one answer of a testRenewer to Renew.
type renewOutcome struct {
	renewed credential.Renewed
	err     error
}

// errTransient is the failure renewTransient answers: it wraps no sentinel,
// which is how a third party that is out of reach reads.
var errTransient = errors.New("the test kind's third party is not reachable")

// renewSucceeds is the outcome that answers r. The test sets IssuedAt,
// ExpiresAt, State, Account and Deadline in r as the case needs.
func renewSucceeds(r credential.Renewed) renewOutcome { return renewOutcome{renewed: r} }

// renewRejected is the outcome of a third party that rejects the original.
func renewRejected() renewOutcome {
	return renewOutcome{err: fmt.Errorf("renew: %w", credential.ErrRejected)}
}

// renewBadParams is the outcome of a third party that rejects the params.
func renewBadParams() renewOutcome {
	return renewOutcome{err: fmt.Errorf("renew: %w", credential.ErrBadParams)}
}

// renewTransient is the outcome of a failure that may pass.
func renewTransient() renewOutcome {
	return renewOutcome{err: fmt.Errorf("renew: %w", errTransient)}
}

// testRenewCall is one Renew call of a testRenewer.
type testRenewCall struct {
	Support credential.Support
	State   map[string][]byte
	Params  map[string]string
}

// testRevokeCall is one Revoke call of a testRenewer.
type testRevokeCall struct {
	Support credential.Support
	State   map[string][]byte
	Fields  map[string][]byte
}

// testDiscardCall is one Discard call of a testRenewer.
type testDiscardCall struct {
	Support credential.Support
	State   map[string][]byte
	Value   map[string][]byte
}

// testRenewer is a credential.Renewer whose answers a case scripts.
//
// Without a script or a function field, Renew answers a value that changes on
// every call: the field "token" holds "value-<n>" for the n-th call. A shared
// renewer (PerHolder false) also returns the state {"refresh": "state-<n>"},
// as a renewer whose original changes on renewal does; a per-holder one
// returns none. Revoke and Discard answer nil.
type testRenewer struct {
	perHolder bool

	// renewFn, revokeFn and discardFn replace the scripted answers when set.
	renewFn   func(ctx context.Context, s credential.Support, state map[string][]byte, params map[string]string) (credential.Renewed, error)
	revokeFn  func(ctx context.Context, s credential.Support, state, fields map[string][]byte) error
	discardFn func(ctx context.Context, s credential.Support, state, value map[string][]byte) error

	renewCalls   fakeCalls[testRenewCall]
	revokeCalls  fakeCalls[testRevokeCall]
	discardCalls fakeCalls[testDiscardCall]

	mu     sync.Mutex
	script []renewOutcome
	taken  int
}

var _ credential.Renewer = (*testRenewer)(nil)

// newSharedRenewer returns a renewer whose uses share one value.
func newSharedRenewer() *testRenewer { return &testRenewer{} }

// newPerHolderRenewer returns a renewer that issues a value per holder alias.
func newPerHolderRenewer() *testRenewer { return &testRenewer{perHolder: true} }

// newScriptedRenewer returns a renewer that answers Renew with the outcomes in
// order and repeats the last one when they run out.
func newScriptedRenewer(perHolder bool, outcomes ...renewOutcome) *testRenewer {
	return &testRenewer{perHolder: perHolder, script: outcomes}
}

// setScript replaces the outcomes and starts again from the first.
func (r *testRenewer) setScript(outcomes ...renewOutcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.script = outcomes
	r.taken = 0
}

func (r *testRenewer) Renew(ctx context.Context, s credential.Support, state map[string][]byte, params map[string]string) (credential.Renewed, error) {
	r.renewCalls.record(testRenewCall{Support: s, State: cloneBytesMap(state), Params: maps.Clone(params)})
	if r.renewFn != nil {
		return r.renewFn(ctx, s, state, params)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.taken++
	if len(r.script) > 0 {
		out := r.script[min(r.taken, len(r.script))-1]
		return out.renewed, out.err
	}
	renewed := credential.Renewed{Fields: map[string][]byte{"token": fmt.Appendf(nil, "value-%d", r.taken)}}
	if !r.perHolder {
		renewed.State = map[string][]byte{"refresh": fmt.Appendf(nil, "state-%d", r.taken)}
	}
	return renewed, nil
}

func (r *testRenewer) Revoke(ctx context.Context, s credential.Support, state, fields map[string][]byte) error {
	r.revokeCalls.record(testRevokeCall{Support: s, State: cloneBytesMap(state), Fields: cloneBytesMap(fields)})
	if r.revokeFn == nil {
		return nil
	}
	return r.revokeFn(ctx, s, state, fields)
}

func (r *testRenewer) Discard(ctx context.Context, s credential.Support, state, value map[string][]byte) error {
	r.discardCalls.record(testDiscardCall{Support: s, State: cloneBytesMap(state), Value: cloneBytesMap(value)})
	if r.discardFn == nil {
		return nil
	}
	return r.discardFn(ctx, s, state, value)
}

func (r *testRenewer) PerHolder() bool { return r.perHolder }

// testDirRefreshCall is one Refresh call of a testDirKind.
type testDirRefreshCall struct {
	Support credential.Support
	Dir     credential.Dir
	Runner  credential.Runner
	Spec    credential.RunSpec
}

// testDirKind is a credential.DirKind whose answers a case scripts.
//
// Unscripted, Inspect reports a usable login, Lock hands out a release that is
// recorded, Refresh answers nil, and Files, IdleAfter and NeedsRunner answer
// the fields of the same name (an empty list, zero and false).
type testDirKind struct {
	files       []string
	idleAfter   time.Duration
	needsRunner bool

	inspectFn func(dir credential.Dir) (credential.DirState, error)
	lockFn    func(ctx context.Context, dir credential.Dir) (func(), error)
	refreshFn func(ctx context.Context, s credential.Support, dir credential.Dir, run credential.Runner, spec credential.RunSpec) error

	filesCalls       fakeCalls[struct{}]
	inspectCalls     fakeCalls[credential.Dir]
	lockCalls        fakeCalls[credential.Dir]
	releaseCalls     fakeCalls[struct{}]
	refreshCalls     fakeCalls[testDirRefreshCall]
	idleAfterCalls   fakeCalls[struct{}]
	needsRunnerCalls fakeCalls[struct{}]
}

var _ credential.DirKind = (*testDirKind)(nil)

func newTestDirKind() *testDirKind { return &testDirKind{} }

func (k *testDirKind) Files() []string {
	k.filesCalls.record(struct{}{})
	return slices.Clone(k.files)
}

func (k *testDirKind) Inspect(dir credential.Dir) (credential.DirState, error) {
	k.inspectCalls.record(dir)
	if k.inspectFn == nil {
		return credential.DirState{Login: credential.LoginUsable}, nil
	}
	return k.inspectFn(dir)
}

func (k *testDirKind) Lock(ctx context.Context, dir credential.Dir) (func(), error) {
	k.lockCalls.record(dir)
	if k.lockFn != nil {
		return k.lockFn(ctx, dir)
	}
	return func() { k.releaseCalls.record(struct{}{}) }, nil
}

func (k *testDirKind) Refresh(ctx context.Context, s credential.Support, dir credential.Dir, run credential.Runner, spec credential.RunSpec) error {
	k.refreshCalls.record(testDirRefreshCall{Support: s, Dir: dir, Runner: run, Spec: spec})
	if k.refreshFn == nil {
		return nil
	}
	return k.refreshFn(ctx, s, dir, run, spec)
}

func (k *testDirKind) IdleAfter() time.Duration {
	k.idleAfterCalls.record(struct{}{})
	return k.idleAfter
}

func (k *testDirKind) NeedsRunner() bool {
	k.needsRunnerCalls.record(struct{}{})
	return k.needsRunner
}

// testSignerCheckCall is one Check call of a testSigner.
type testSignerCheckCall struct {
	Support credential.Support
	Owner   credential.Owner
	Fields  map[string][]byte
}

// testSignerStateCall is one Available or Keys call of a testSigner.
type testSignerStateCall struct {
	Support credential.Support
	State   map[string][]byte
}

// testSignerSignCall is one Sign call of a testSigner.
type testSignerSignCall struct {
	Support credential.Support
	State   map[string][]byte
	Request credential.SignRequest
}

// testSigner is a credential.Signer whose answers a case scripts.
//
// Unscripted, Available says the credential can sign (an empty reason and
// true), so a credential of a kind that uses it is available; Check, Keys and
// Sign answer zero values and nil.
type testSigner struct {
	checkFn     func(ctx context.Context, s credential.Support, owner credential.Owner, fields map[string][]byte) error
	availableFn func(ctx context.Context, s credential.Support, state map[string][]byte) (credential.Reason, bool)
	keysFn      func(ctx context.Context, s credential.Support, state map[string][]byte) ([]credential.PublicKey, error)
	signFn      func(ctx context.Context, s credential.Support, state map[string][]byte, r credential.SignRequest) ([]byte, error)

	checkCalls     fakeCalls[testSignerCheckCall]
	availableCalls fakeCalls[testSignerStateCall]
	keysCalls      fakeCalls[testSignerStateCall]
	signCalls      fakeCalls[testSignerSignCall]
}

var _ credential.Signer = (*testSigner)(nil)

func newTestSigner() *testSigner { return &testSigner{} }

func (g *testSigner) Check(ctx context.Context, s credential.Support, owner credential.Owner, fields map[string][]byte) error {
	g.checkCalls.record(testSignerCheckCall{Support: s, Owner: owner, Fields: cloneBytesMap(fields)})
	if g.checkFn == nil {
		return nil
	}
	return g.checkFn(ctx, s, owner, fields)
}

func (g *testSigner) Available(ctx context.Context, s credential.Support, state map[string][]byte) (credential.Reason, bool) {
	g.availableCalls.record(testSignerStateCall{Support: s, State: cloneBytesMap(state)})
	if g.availableFn == nil {
		return "", true
	}
	return g.availableFn(ctx, s, state)
}

func (g *testSigner) Keys(ctx context.Context, s credential.Support, state map[string][]byte) ([]credential.PublicKey, error) {
	g.keysCalls.record(testSignerStateCall{Support: s, State: cloneBytesMap(state)})
	if g.keysFn == nil {
		return nil, nil
	}
	return g.keysFn(ctx, s, state)
}

func (g *testSigner) Sign(ctx context.Context, s credential.Support, state map[string][]byte, r credential.SignRequest) ([]byte, error) {
	g.signCalls.record(testSignerSignCall{Support: s, State: cloneBytesMap(state), Request: r})
	if g.signFn == nil {
		return nil, nil
	}
	return g.signFn(ctx, s, state, r)
}
