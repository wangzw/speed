package delivery

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// prepareDeclaration is what the carrier of a prepare case declares for a
// directory it needs something for.
type prepareDeclaration struct {
	Path   string
	Target string
}

// prepareHelperConfig is a configuration with one helper program.
func prepareHelperConfig() config {
	return config{
		helpers:       map[string][]byte{"amd64": []byte("helper-program")},
		helperDigests: map[string]string{"amd64": "digest"},
	}
}

// previewDirs answers every alias that names the directory credential with a
// reference of its own, as Uses.Preview does.
func previewDirs(ctx context.Context, _ credential.HoldOptions, uses map[string]credential.Use) (map[string]credential.DirRef, error) {
	tenantID, err := fakeTenant(ctx)
	if err != nil {
		return nil, err
	}
	refs := map[string]credential.DirRef{}
	for alias, use := range uses {
		if use.Credential == planDirID {
			refs[alias] = credential.DirRef{Tenant: tenantID, Credential: use.Credential, Path: "/srv/dirs/" + alias}
		}
	}
	return refs, nil
}

// prepareDeliveries builds a delivery with the scripted credentials and a
// helper program configured, whose Preview answers previewDirs, and enters a
// tenant. The options follow the defaults and so override them.
func prepareDeliveries(t *testing.T, opts ...testOption) (*testDeliveries, context.Context) {
	t.Helper()
	opts = append([]testOption{withConfig(prepareHelperConfig())}, opts...)
	td := newTestDeliveries(t, engines[0], opts...)
	scriptPlanCredentials(td.creds)
	td.uses.previewFn = previewDirs
	return td, td.enter(t, "tenant-one")
}

// twoDirPlan is validPlan with a second directory mounted first, under the
// alias dir2 of the same credential.
func twoDirPlan() Plan {
	p := validPlan()
	p.Use["dir2"] = credential.Use{Credential: planDirID}
	p.Dirs = []DirMount{{Alias: "dir2", Target: "/mnt/second"}, {Alias: "dir", Target: "/mnt/data"}}
	return p
}

// returnedAsIs reports whether err is want itself or carries want's text and
// chain unchanged, that is not wrapped in anything.
func returnedAsIs(err, want error) bool {
	return err != nil && errors.Is(err, want) && err.Error() == want.Error()
}

// wantReached fails the case unless Preview, DeclareDir and SocketAddress were
// called exactly as often as given.
func wantReached(t *testing.T, td *testDeliveries, preview, declare, socket int) {
	t.Helper()
	if n := td.uses.previewCalls.count(); n != preview {
		t.Errorf("Preview was called %d times, want %d", n, preview)
	}
	if n := td.carrier.declareDirCalls.count(); n != declare {
		t.Errorf("DeclareDir was called %d times, want %d", n, declare)
	}
	if n := td.carrier.socketAddressCalls.count(); n != socket {
		t.Errorf("SocketAddress was called %d times, want %d", n, socket)
	}
}

// TestPrepareDirDeclarations checks that the declarations come back in the
// order of Dirs, that a carrier that declares nothing leaves the declaration
// nil, and that a directory Preview does not locate makes the plan invalid.
func TestPrepareDirDeclarations(t *testing.T) {
	td, ctx := prepareDeliveries(t)
	td.carrier.declareDirFn = func(_ context.Context, ref credential.DirRef, target string) (any, error) {
		if ref.Path == "/srv/dirs/dir2" {
			return nil, nil
		}
		return prepareDeclaration{Path: ref.Path, Target: target}, nil
	}
	p := twoDirPlan()

	got, err := td.d.Prepare(ctx, fakeCarrierKind, p)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	want := Prepared{
		Dirs: []DirDeclaration{
			{Alias: "dir2", Target: "/mnt/second"},
			{Alias: "dir", Target: "/mnt/data", Declaration: prepareDeclaration{Path: "/srv/dirs/dir", Target: "/mnt/data"}},
		},
		Helper: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Prepare = %+v, want %+v", got, want)
	}
	if got.Dirs[0].Declaration != nil {
		t.Errorf("the declaration of a directory the carrier declares nothing for = %#v, want nil", got.Dirs[0].Declaration)
	}
	wantDeclared := []fakeDeclareDirCall{
		{Ref: credential.DirRef{Tenant: "tenant-one", Credential: planDirID, Path: "/srv/dirs/dir2"}, Target: "/mnt/second"},
		{Ref: credential.DirRef{Tenant: "tenant-one", Credential: planDirID, Path: "/srv/dirs/dir"}, Target: "/mnt/data"},
	}
	if calls := td.carrier.declareDirCalls.all(); !reflect.DeepEqual(calls, wantDeclared) {
		t.Errorf("DeclareDir calls = %+v, want %+v", calls, wantDeclared)
	}
	previews := td.uses.previewCalls.all()
	if len(previews) != 1 {
		t.Fatalf("Preview was called %d times, want once", len(previews))
	}
	if o := previews[0].Options; o.OnBehalfOf != p.OnBehalfOf || o.User == nil || *o.User != *p.User || o.IdleAfter != 0 {
		t.Errorf("Preview options = %+v, want OnBehalfOf and User of the plan and nothing else", o)
	}
	if !reflect.DeepEqual(previews[0].Uses, p.Use) {
		t.Errorf("Preview uses = %+v, want the Use of the plan", previews[0].Uses)
	}

	missing, ctxMissing := prepareDeliveries(t)
	missing.uses.previewFn = func(context.Context, credential.HoldOptions, map[string]credential.Use) (map[string]credential.DirRef, error) {
		return map[string]credential.DirRef{}, nil
	}
	_, err = missing.d.Prepare(ctxMissing, fakeCarrierKind, validPlan())
	wantInvalidPlan(t, "a directory Preview does not locate", err)
	wantReached(t, missing, 1, 0, 1)
}

// TestPrepareReportsHelper checks that Helper is true exactly when the plan
// has a helper item, and that only an ssh-agent helper asks the carrier for a
// socket address.
func TestPrepareReportsHelper(t *testing.T) {
	for _, c := range []struct {
		name    string
		items   []Item
		helper  bool
		sockets int
	}{
		{"environment variables", []Item{envItem("A", marked("${tok.token}"))}, false, 0},
		{"a file", []Item{fileItem("/f", marked("${tok.token}"))}, false, 0},
		{"no items", nil, false, 0},
		{"a git helper", []Item{routedHelper("/h", protocolGit, map[string]string{"password": marked("${tok.token}")})}, true, 0},
		{"an ssh-agent helper", []Item{agentHelper(planAgentPath, planSocket, "${ssh.key}")}, true, 1},
		{"both", []Item{
			routedHelper("/h", protocolPlain, map[string]string{"value": marked("${tok.token}")}),
			agentHelper(planAgentPath, planSocket, "${ssh.key}"),
		}, true, 1},
	} {
		td, ctx := prepareDeliveries(t)
		p := withItems(validPlan(), c.items...)
		p.Dirs = nil
		got, err := td.d.Prepare(ctx, fakeCarrierKind, p)
		if err != nil {
			t.Errorf("%s: Prepare: %v", c.name, err)
			continue
		}
		if want := (Prepared{Helper: c.helper}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Prepare = %+v, want %+v", c.name, got, want)
		}
		wantReached(t, td, 1, 0, c.sockets)
		for _, call := range td.carrier.socketAddressCalls.all() {
			if call.ID != "" || call.Helper.Path != planAgentPath || call.Helper.Socket != planSocket {
				t.Errorf("%s: SocketAddress was called with %+v, want the ssh-agent helper and no environment", c.name, call)
			}
		}
	}
}

// TestPrepareUnknownCarrierKind checks that a kind no carrier is registered
// for answers ErrUnsupported before anything else is asked.
func TestPrepareUnknownCarrierKind(t *testing.T) {
	td, ctx := prepareDeliveries(t)
	_, err := td.d.Prepare(ctx, "nowhere", validPlan())
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("Prepare of an unregistered kind: err = %v, want ErrUnsupported", err)
	}
	wantReached(t, td, 0, 0, 0)
	if n := td.creds.getCalls.count() + td.creds.kindsCalls.count(); n != 0 {
		t.Errorf("the credentials were asked %d times, want never", n)
	}
}

// TestPrepareHelperWithoutConfig checks that a plan with a helper item answers
// ErrUnsupported when no helper program is configured, and that a plan without
// one does not need it.
func TestPrepareHelperWithoutConfig(t *testing.T) {
	td, ctx := prepareDeliveries(t, withConfig(config{}))
	_, err := td.d.Prepare(ctx, fakeCarrierKind, validPlan())
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("Prepare with a helper item and no helper program: err = %v, want ErrUnsupported", err)
	}
	wantReached(t, td, 0, 0, 0)

	p := withItems(validPlan(), envItem("A", marked("${tok.token}")))
	if _, err = td.d.Prepare(ctx, fakeCarrierKind, p); err != nil {
		t.Errorf("Prepare without a helper item and without a helper program: %v", err)
	}
}

// TestPrepareSocketAddressUnsupported checks that the carrier's answer for an
// ssh-agent helper's socket is returned as it is, and that nothing is declared
// or previewed after it.
func TestPrepareSocketAddressUnsupported(t *testing.T) {
	td, ctx := prepareDeliveries(t)
	refusal := fmt.Errorf("%w: no socket directory is configured", ErrUnsupported)
	td.carrier.socketAddressFn = func(context.Context, string, HelperTarget) (string, error) { return "", refusal }

	_, err := td.d.Prepare(ctx, fakeCarrierKind, validPlan())
	if !returnedAsIs(err, refusal) {
		t.Errorf("Prepare: err = %v, want the carrier's error as it is", err)
	}
	wantReached(t, td, 0, 0, 1)
}

// TestPrepareInvalidPlanSkipsPreview checks that a plan that breaks a rule
// answers ErrInvalidPlan without asking the core or the carrier.
func TestPrepareInvalidPlanSkipsPreview(t *testing.T) {
	for _, c := range planCasesInvalid() {
		td, ctx := prepareDeliveries(t)
		_, err := td.d.Prepare(ctx, fakeCarrierKind, c.plan)
		wantInvalidPlan(t, c.name, err)
		wantReached(t, td, 0, 0, 0)
	}
}

// planCasesInvalid lists plans that break one rule each of the plan check and
// of the directory check.
func planCasesInvalid() []planCase {
	base := validPlan()
	relative := validPlan()
	relative.Dirs = []DirMount{{Alias: "dir", Target: "mnt/data"}}
	return []planCase{
		{"a variable name with =", withItems(base, envItem("A=B", marked("x")))},
		{"an unknown calling convention", withItems(base, routedHelper("/h", "nope", map[string]string{"value": marked("x")}))},
		{"an alias that is not in Use", withItems(base, envItem("A", marked("${nowhere.token}")))},
		{"a file inside a directory", withItems(base, fileItem("/mnt/data/f", marked("x")))},
		{"a directory that is not absolute", relative},
	}
}

// TestPrepareDirsNeedUser checks that Dirs without User is invalid, whether or
// not the environment has recorded one.
func TestPrepareDirsNeedUser(t *testing.T) {
	td, ctx := prepareDeliveries(t)
	p := validPlan()
	p.User = nil
	_, err := td.d.Prepare(ctx, fakeCarrierKind, p)
	wantInvalidPlan(t, "Dirs without User", err)
	wantReached(t, td, 0, 0, 0)

	p.Dirs = nil
	if _, err = td.d.Prepare(ctx, fakeCarrierKind, p); err != nil {
		t.Errorf("Prepare without Dirs and without User: %v", err)
	}
}

// TestPreparePassesCoreSentinels checks that what Preview answers is returned
// as it is and that no directory is declared after it.
func TestPreparePassesCoreSentinels(t *testing.T) {
	for _, sentinel := range []error{credential.ErrNotPermitted, credential.ErrInvalidUse} {
		td, ctx := prepareDeliveries(t)
		refusal := fmt.Errorf("%w: scripted", sentinel)
		td.uses.previewFn = func(context.Context, credential.HoldOptions, map[string]credential.Use) (map[string]credential.DirRef, error) {
			return nil, refusal
		}
		_, err := td.d.Prepare(ctx, fakeCarrierKind, validPlan())
		if !returnedAsIs(err, refusal) {
			t.Errorf("Prepare when Preview answers %v: err = %v, want it as it is", sentinel, err)
		}
		wantReached(t, td, 1, 0, 1)
	}

	td, ctx := prepareDeliveries(t)
	refusal := fmt.Errorf("%w: scripted", credential.ErrUnavailable)
	td.carrier.declareDirFn = func(context.Context, credential.DirRef, string) (any, error) { return nil, refusal }
	_, err := td.d.Prepare(ctx, fakeCarrierKind, validPlan())
	if !returnedAsIs(err, refusal) {
		t.Errorf("Prepare when DeclareDir fails: err = %v, want it as it is", err)
	}
}

// TestPrepareWritesNothing checks that a successful Prepare leaves both tables
// empty and neither writes to the environment, takes a lease, holds the uses
// nor converges.
func TestPrepareWritesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td := newTestDeliveries(t, e, withConfig(prepareHelperConfig()))
		scriptPlanCredentials(td.creds)
		td.uses.previewFn = previewDirs
		ctx := td.enter(t, "tenant-one")

		if _, err := td.d.Prepare(ctx, fakeCarrierKind, twoDirPlan()); err != nil {
			t.Fatalf("Prepare: %v", err)
		}

		session := td.database.session(t)
		for _, table := range []any{&planRow{}, &deliveryRow{}} {
			var rows int64
			if err := session.Model(table).Count(&rows).Error; err != nil {
				t.Fatalf("counting the rows of %T: %v", table, err)
			}
			if rows != 0 {
				t.Errorf("%T has %d rows after Prepare, want none", table, rows)
			}
		}
		c := td.carrier
		for name, n := range map[string]int{
			"WriteFile":     c.writeFileCalls.count(),
			"RemoveFile":    c.removeFileCalls.count(),
			"CheckDir":      c.checkDirCalls.count(),
			"PlaceDir":      c.placeDirCalls.count(),
			"UnplaceDir":    c.unplaceDirCalls.count(),
			"PlaceSocket":   c.placeSocketCalls.count(),
			"RemoveSocket":  c.removeSocketCalls.count(),
			"HelperChannel": c.helperChannelCalls.count(),
			"Stat":          c.statCalls.count(),
			"acquire":       td.leases.acquireCalls.count(),
			"converge":      td.converger.convergeCalls.count(),
			"Hold":          td.uses.holdCalls.count(),
			"Refresh":       td.uses.refreshCalls.count(),
			"Release":       td.uses.releaseCalls.count(),
			"Snapshot":      td.uses.snapshotCalls.count(),
			"Value":         td.uses.valueCalls.count(),
		} {
			if n != 0 {
				t.Errorf("Prepare called %s %d times, want never", name, n)
			}
		}
	})
}

// TestPrepareNeedsTenant checks that a context without a tenant answers
// ErrNotFound and reaches nothing.
func TestPrepareNeedsTenant(t *testing.T) {
	td, _ := prepareDeliveries(t)
	_, err := td.d.Prepare(t.Context(), fakeCarrierKind, validPlan())
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Prepare without a tenant: err = %v, want ErrNotFound", err)
	}
	wantReached(t, td, 0, 0, 0)
	if n := td.creds.getCalls.count() + td.creds.kindsCalls.count(); n != 0 {
		t.Errorf("the credentials were asked %d times, want never", n)
	}
}
