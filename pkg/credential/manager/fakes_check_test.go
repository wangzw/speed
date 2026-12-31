package manager

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
)

// concurrently runs fn n times at once and waits for all of them.
func concurrently(n int, fn func(i int)) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { fn(i) })
	}
	wg.Wait()
}

// concurrentCalls is how many goroutines call a double at once.
const concurrentCalls = 32

func TestFakeTunablesAnswerAsSet(t *testing.T) {
	ctx := t.Context()
	f := newFakeTunables()
	f.TenantMaxCredentials = 7
	f.UserMaxCredentials = 3

	answers := []struct {
		name      string
		got, want any
	}{
		{"renewBefore", f.renewBefore(ctx), 0.25},
		{"renewInterval", f.renewInterval(ctx), 30 * time.Second},
		{"renewTimeout", f.renewTimeout(ctx), 10 * time.Second},
		{"refreshTimeout", f.refreshTimeout(ctx), 2 * time.Minute},
		{"leaseDuration", f.leaseDuration(ctx, 10*time.Second), 5 * time.Minute},
		{"useIdleAfter", f.useIdleAfter(ctx), 12 * time.Hour},
		{"revokeAttempts", f.revokeAttempts(ctx), 5},
		{"scanInterval", f.scanInterval(ctx), 2 * time.Minute},
		{"snapshotLimit", f.snapshotLimit(ctx), int64(512 << 10)},
		{"authSessionTTL", f.authSessionTTL(ctx), 5 * time.Minute},
		{"expiryNotice", f.expiryNotice(ctx), 72 * time.Hour},
		{"tenantMaxCredentials", f.tenantMaxCredentials(ctx, "acme"), 7},
		{"userMaxCredentials", f.userMaxCredentials(ctx), 3},
	}
	wantCalls := make([]string, 0, len(answers))
	for _, a := range answers {
		if a.got != a.want {
			t.Errorf("%s answered %v, want %v", a.name, a.got, a.want)
		}
		wantCalls = append(wantCalls, a.name)
	}
	if got := f.calls.all(); !slices.Equal(got, wantCalls) {
		t.Errorf("recorded calls %v, want %v", got, wantCalls)
	}
	if got := f.tenants.all(); !slices.Equal(got, []string{"acme"}) {
		t.Errorf("tenants asked about %v, want [acme]", got)
	}

	if got := f.leaseDuration(ctx, 10*time.Minute); got != 11*time.Minute {
		t.Errorf("leaseDuration for a timeout past the setting = %v, want the timeout plus a minute", got)
	}

	f.RenewBefore = 0.5
	f.RevokeAttempts = 1
	if got := f.renewBefore(ctx); got != 0.5 {
		t.Errorf("renewBefore after the field changed = %v, want 0.5", got)
	}
	if got := f.revokeAttempts(ctx); got != 1 {
		t.Errorf("revokeAttempts after the field changed = %v, want 1", got)
	}

	var zero fakeTunables
	if zero.renewInterval(ctx) != 0 || zero.revokeAttempts(ctx) != 0 || zero.snapshotLimit(ctx) != 0 {
		t.Error("a zero fakeTunables does not answer zeros")
	}

	var shared fakeTunables
	concurrently(concurrentCalls, func(int) {
		shared.renewInterval(ctx)
		shared.tenantMaxCredentials(ctx, "acme")
	})
	if n := shared.calls.count(); n != 2*concurrentCalls {
		t.Errorf("recorded %d concurrent calls, want %d", n, 2*concurrentCalls)
	}
}

func TestFakeSeamsRecordAndScript(t *testing.T) {
	ctx := t.Context()
	boom := errors.New("boom")

	t.Run("renewer", func(t *testing.T) {
		var r fakeRenewer
		target := renewTarget{tenant: "acme", credentialID: "c1", holder: credential.Holder{Kind: "sandbox", ID: "s1"}, alias: "a"}
		if err := r.renew(ctx, target, renewBackground); err != nil {
			t.Errorf("unscripted renew = %v, want nil", err)
		}
		r.renewFn = func(_ context.Context, got renewTarget, mode renewMode) error {
			if got != target || mode != renewForeground {
				t.Errorf("renewFn got %+v, %d", got, mode)
			}
			return boom
		}
		if err := r.renew(ctx, target, renewForeground); !errors.Is(err, boom) {
			t.Errorf("scripted renew = %v, want boom", err)
		}
		want := []fakeRenewCall{{target, renewBackground}, {target, renewForeground}}
		if got := r.renewCalls.all(); !slices.Equal(got, want) {
			t.Errorf("renew calls %+v, want %+v", got, want)
		}
		r.renewFn = nil
		concurrently(concurrentCalls, func(int) { _ = r.renew(ctx, target, renewBackground) })
		if n := r.renewCalls.count(); n != 2+concurrentCalls {
			t.Errorf("recorded %d renew calls, want %d", n, 2+concurrentCalls)
		}
	})

	t.Run("revoker", func(t *testing.T) {
		var r fakeRevoker
		sel := revokeSelector{credentialID: "c1"}
		if err := r.revokeMarked(ctx, "acme", sel); err != nil {
			t.Errorf("unscripted revokeMarked = %v, want nil", err)
		}
		r.revokeMarkedFn = func(_ context.Context, tenant string, got revokeSelector) error {
			if tenant != "acme" || got != sel {
				t.Errorf("revokeMarkedFn got %q, %+v", tenant, got)
			}
			return boom
		}
		if err := r.revokeMarked(ctx, "acme", sel); !errors.Is(err, boom) {
			t.Errorf("scripted revokeMarked = %v, want boom", err)
		}
		want := []fakeRevokeCall{{"acme", sel}, {"acme", sel}}
		if got := r.revokeMarkedCalls.all(); !slices.Equal(got, want) {
			t.Errorf("revokeMarked calls %+v, want %+v", got, want)
		}
		concurrently(concurrentCalls, func(int) { _ = r.revokeMarked(ctx, "acme", sel) })
		if n := r.revokeMarkedCalls.count(); n != 2+concurrentCalls {
			t.Errorf("recorded %d revokeMarked calls, want %d", n, 2+concurrentCalls)
		}
	})

	t.Run("changes", func(t *testing.T) {
		var c fakeChanges
		holders := []credential.Holder{{Kind: "sandbox", ID: "s1"}, {Kind: "sandbox", ID: "s2"}}
		evt := event.Event{ID: "e1", Type: "credential.credential.created"}
		if err := c.bump(nil, "acme", holders); err != nil {
			t.Errorf("unscripted bump = %v, want nil", err)
		}
		if err := c.stage(nil, evt); err != nil {
			t.Errorf("unscripted stage = %v, want nil", err)
		}
		holders[0].ID = "changed"
		bumps := c.bumpCalls.all()
		if len(bumps) != 1 || bumps[0].Tenant != "acme" || !slices.Equal(bumps[0].Holders,
			[]credential.Holder{{Kind: "sandbox", ID: "s1"}, {Kind: "sandbox", ID: "s2"}}) {
			t.Errorf("bump calls %+v: want the tenant and the holders as they were given", bumps)
		}
		if got := c.stageCalls.all(); len(got) != 1 || got[0].ID != "e1" {
			t.Errorf("stage calls %+v, want the event e1", got)
		}

		c.bumpFn = func(*gorm.DB, string, []credential.Holder) error { return boom }
		c.stageFn = func(_ *gorm.DB, got event.Event) error {
			if got.ID != "e1" {
				t.Errorf("stageFn got event %q", got.ID)
			}
			return boom
		}
		if err := c.bump(nil, "acme", holders); !errors.Is(err, boom) {
			t.Errorf("scripted bump = %v, want boom", err)
		}
		if err := c.stage(nil, evt); !errors.Is(err, boom) {
			t.Errorf("scripted stage = %v, want boom", err)
		}
		if c.bumpCalls.count() != 2 || c.stageCalls.count() != 2 {
			t.Errorf("recorded %d bumps and %d stages, want 2 each", c.bumpCalls.count(), c.stageCalls.count())
		}
		concurrently(concurrentCalls, func(int) {
			_ = c.bump(nil, "acme", holders)
			_ = c.stage(nil, evt)
		})
		if n := c.bumpCalls.count(); n != 2+concurrentCalls {
			t.Errorf("recorded %d bumps, want %d", n, 2+concurrentCalls)
		}
	})

	t.Run("dirs", func(t *testing.T) {
		var d fakeDirStore
		if err := d.create(ctx, "acme", "c1"); err != nil {
			t.Errorf("unscripted create = %v, want nil", err)
		}
		if path, err := d.ensure(ctx, "acme", "c1"); path != "" || err != nil {
			t.Errorf("unscripted ensure = %q, %v, want an empty path and nil", path, err)
		}
		if err := d.clear(ctx, "acme", "c1"); err != nil {
			t.Errorf("unscripted clear = %v, want nil", err)
		}
		if err := d.remove(ctx, "acme", "c1"); err != nil {
			t.Errorf("unscripted remove = %v, want nil", err)
		}
		row := credentialRow{ID: "c1", Kind: "tree"}
		if err := d.refresh(ctx, row, renewForeground); err != nil {
			t.Errorf("unscripted refresh = %v, want nil", err)
		}
		if d.rootMounted(ctx) {
			t.Error("unscripted rootMounted = true, want false")
		}

		d.createFn = func(context.Context, string, string) error { return boom }
		d.ensureFn = func(_ context.Context, tenant, id string) (string, error) { return "/root/" + tenant + "/" + id, nil }
		d.clearFn = func(context.Context, string, string) error { return boom }
		d.removeFn = func(context.Context, string, string) error { return boom }
		d.refreshFn = func(_ context.Context, got credentialRow, mode renewMode) error {
			if got.ID != "c1" || mode != renewBackground {
				t.Errorf("refreshFn got %q, %d", got.ID, mode)
			}
			return boom
		}
		d.rootMountedFn = func(context.Context) bool { return true }
		for name, err := range map[string]error{
			"create":  d.create(ctx, "acme", "c2"),
			"clear":   d.clear(ctx, "acme", "c2"),
			"remove":  d.remove(ctx, "acme", "c2"),
			"refresh": d.refresh(ctx, row, renewBackground),
		} {
			if !errors.Is(err, boom) {
				t.Errorf("scripted %s = %v, want boom", name, err)
			}
		}
		if path, err := d.ensure(ctx, "acme", "c2"); path != "/root/acme/c2" || err != nil {
			t.Errorf("scripted ensure = %q, %v", path, err)
		}
		if !d.rootMounted(ctx) {
			t.Error("scripted rootMounted = false, want true")
		}

		second := []fakeDirCall{{"acme", "c1"}, {"acme", "c2"}}
		for name, got := range map[string][]fakeDirCall{
			"create": d.createCalls.all(), "ensure": d.ensureCalls.all(),
			"clear": d.clearCalls.all(), "remove": d.removeCalls.all(),
		} {
			if !slices.Equal(got, second) {
				t.Errorf("%s calls %+v, want %+v", name, got, second)
			}
		}
		wantRefresh := []fakeDirRefreshCall{{row, renewForeground}, {row, renewBackground}}
		if got := d.refreshCalls.all(); !reflect.DeepEqual(got, wantRefresh) {
			t.Errorf("refresh calls %+v, want %+v", got, wantRefresh)
		}
		if n := d.rootMountedCalls.count(); n != 2 {
			t.Errorf("recorded %d rootMounted calls, want 2", n)
		}
		concurrently(concurrentCalls, func(int) {
			_ = d.create(ctx, "acme", "c3")
			_ = d.refresh(ctx, row, renewBackground)
			_ = d.rootMounted(ctx)
		})
		if d.createCalls.count() != 2+concurrentCalls || d.refreshCalls.count() != 2+concurrentCalls ||
			d.rootMountedCalls.count() != 2+concurrentCalls {
			t.Errorf("concurrent calls recorded %d creates, %d refreshes, %d rootMounted; want %d each",
				d.createCalls.count(), d.refreshCalls.count(), d.rootMountedCalls.count(), 2+concurrentCalls)
		}
	})

	t.Run("deleter", func(t *testing.T) {
		var d fakeDeleter
		if err := d.deleteCredential(ctx, "acme", "c1", deleteRequested); err != nil {
			t.Errorf("unscripted deleteCredential = %v, want nil", err)
		}
		d.deleteCredentialFn = func(_ context.Context, tenant, id string, m deleteMode) error {
			if tenant != "acme" || id != "c2" || m != deleteHook {
				t.Errorf("deleteCredentialFn got %q, %q, %d", tenant, id, m)
			}
			return boom
		}
		if err := d.deleteCredential(ctx, "acme", "c2", deleteHook); !errors.Is(err, boom) {
			t.Errorf("scripted deleteCredential = %v, want boom", err)
		}
		want := []fakeDeleteCall{{"acme", "c1", deleteRequested}, {"acme", "c2", deleteHook}}
		if got := d.deleteCredentialCalls.all(); !slices.Equal(got, want) {
			t.Errorf("deleteCredential calls %+v, want %+v", got, want)
		}
		concurrently(concurrentCalls, func(int) { _ = d.deleteCredential(ctx, "acme", "c2", deleteHook) })
		if n := d.deleteCredentialCalls.count(); n != 2+concurrentCalls {
			t.Errorf("recorded %d calls, want %d", n, 2+concurrentCalls)
		}
	})

	t.Run("runner", func(t *testing.T) {
		var r fakeRunner
		spec := credential.RunSpec{Image: "tool:1", Target: "/work", Timeout: time.Minute}
		if code, err := r.Run(ctx, spec); code != 0 || err != nil {
			t.Errorf("unscripted Run = %d, %v, want 0 and nil", code, err)
		}
		if err := r.Sweep(ctx); err != nil {
			t.Errorf("unscripted Sweep = %v, want nil", err)
		}
		r.runFn = func(_ context.Context, got credential.RunSpec) (int, error) {
			if got.Image != "tool:1" {
				t.Errorf("runFn got image %q", got.Image)
			}
			return 3, boom
		}
		r.sweepFn = func(context.Context) error { return boom }
		if code, err := r.Run(ctx, spec); code != 3 || !errors.Is(err, boom) {
			t.Errorf("scripted Run = %d, %v, want 3 and boom", code, err)
		}
		if err := r.Sweep(ctx); !errors.Is(err, boom) {
			t.Errorf("scripted Sweep = %v, want boom", err)
		}
		if got := r.runCalls.all(); len(got) != 2 || got[0].Image != "tool:1" || got[1].Target != "/work" {
			t.Errorf("Run calls %+v", got)
		}
		if n := r.sweepCalls.count(); n != 2 {
			t.Errorf("recorded %d Sweep calls, want 2", n)
		}
		concurrently(concurrentCalls, func(int) {
			_, _ = r.Run(ctx, spec)
			_ = r.Sweep(ctx)
		})
		if r.runCalls.count() != 2+concurrentCalls || r.sweepCalls.count() != 2+concurrentCalls {
			t.Errorf("concurrent calls recorded %d Runs and %d Sweeps, want %d each",
				r.runCalls.count(), r.sweepCalls.count(), 2+concurrentCalls)
		}
	})

	t.Run("listener", func(t *testing.T) {
		var l fakeListener
		h := credential.Holder{Kind: "sandbox", ID: "s1"}
		l.HolderChanged(ctx, "acme", h)
		var seen []string
		var mu sync.Mutex
		l.holderChangedFn = func(_ context.Context, tenant string, got credential.Holder) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, tenant+"/"+got.Kind+"/"+got.ID)
		}
		l.HolderChanged(ctx, "beta", h)
		want := []fakeHolderChange{{"acme", h}, {"beta", h}}
		if got := l.holderChangedCalls.all(); !slices.Equal(got, want) {
			t.Errorf("HolderChanged calls %+v, want %+v", got, want)
		}
		if !slices.Equal(seen, []string{"beta/sandbox/s1"}) {
			t.Errorf("the scripted function saw %v, want only the second call", seen)
		}
		concurrently(concurrentCalls, func(int) { l.HolderChanged(ctx, "acme", h) })
		if n := l.holderChangedCalls.count(); n != 2+concurrentCalls {
			t.Errorf("recorded %d calls, want %d", n, 2+concurrentCalls)
		}
	})

	t.Run("audit sink", func(t *testing.T) {
		sink := &auditSink{}
		var _ audit.Audit = sink
		if err := sink.Record(ctx, audit.Entry{Action: auditValueIssued}); err != nil {
			t.Errorf("Record = %v, want nil", err)
		}
		sink.err = boom
		if err := sink.Record(ctx, audit.Entry{Action: auditRemoved, Detail: map[string]string{"credential_id": "c1"}}); !errors.Is(err, boom) {
			t.Errorf("Record with err set = %v, want boom", err)
		}
		if got := sink.taken(); len(got) != 2 || got[0].Action != auditValueIssued || got[1].Action != auditRemoved {
			t.Errorf("taken = %+v, want the two entries in order", got)
		}
		if got := sink.forAction(auditRemoved); len(got) != 1 || got[0].Detail["credential_id"] != "c1" {
			t.Errorf("forAction(removed) = %+v, want the second entry", got)
		}
		if got := sink.forAction(auditInvalidated); len(got) != 0 {
			t.Errorf("forAction(invalidated) = %+v, want none", got)
		}
		if n := len(sink.taken()); n != 2 {
			t.Errorf("forAction changed the recorded entries: %d left", n)
		}
		concurrently(concurrentCalls, func(int) { _ = sink.Record(ctx, audit.Entry{Action: auditSignatureMade}) })
		if n := len(sink.forAction(auditSignatureMade)); n != concurrentCalls {
			t.Errorf("recorded %d concurrent entries, want %d", n, concurrentCalls)
		}
	})
}

func TestFakeChangesHoldsAfterCommit(t *testing.T) {
	// A registration is accepted only inside a transaction manager.transact
	// opened, so the cases register through one.
	tm := newTestManager(t, engines[0])
	ctx := tm.seeded(t)
	inTransact := func(fn func(tx *gorm.DB) error) error {
		t.Helper()
		return tm.m.transact(ctx, fn)
	}

	var c fakeChanges
	var order []string
	register := func(label string) error {
		return inTransact(func(tx *gorm.DB) error {
			return c.afterCommit(tx, func() { order = append(order, label) })
		})
	}
	for _, label := range []string{"first", "second", "third"} {
		if err := register(label); err != nil {
			t.Fatalf("registering %s: %v", label, err)
		}
	}
	if len(order) != 0 || c.ran() != 0 {
		t.Fatalf("functions ran before the test ran them: %v (%d)", order, c.ran())
	}
	if c.registered() != 3 || c.pending() != 3 {
		t.Errorf("registered %d and %d pending, want 3 and 3", c.registered(), c.pending())
	}
	if n := c.afterCommitCalls.count(); n != 3 {
		t.Errorf("recorded %d registration calls, want 3", n)
	}

	if n := c.runPending(); n != 3 {
		t.Errorf("runPending ran %d, want 3", n)
	}
	if got := strings.Join(order, ","); got != "first,second,third" {
		t.Errorf("functions ran as %q, want first,second,third", got)
	}
	if c.ran() != 3 || c.pending() != 0 {
		t.Errorf("after running: %d ran and %d pending, want 3 and 0", c.ran(), c.pending())
	}
	if n := c.runPending(); n != 0 || len(order) != 3 {
		t.Errorf("a second runPending ran %d (order %v), want none: each function runs once", n, order)
	}

	t.Run("a refused registration is recorded and held nowhere", func(t *testing.T) {
		var refusing fakeChanges
		tx := &gorm.DB{}
		refused := errors.New("registered outside manager.transact")
		ranRefused := false
		refusing.afterCommitFn = func(got *gorm.DB, fn func()) error {
			if got != tx || fn == nil {
				t.Errorf("afterCommitFn got %p and a nil function %v", got, fn == nil)
			}
			return refused
		}
		if err := refusing.afterCommit(tx, func() { ranRefused = true }); !errors.Is(err, refused) {
			t.Fatalf("afterCommit = %v, want the scripted error", err)
		}
		if refusing.registered() != 0 || refusing.pending() != 0 || refusing.runPending() != 0 || ranRefused {
			t.Errorf("a refused function was held or ran: registered %d, pending %d, ran %v",
				refusing.registered(), refusing.pending(), ranRefused)
		}
		calls := refusing.afterCommitCalls.all()
		if len(calls) != 1 || calls[0].Tx != tx || !errors.Is(calls[0].Err, refused) {
			t.Errorf("registration calls %+v, want one with the handle and the error", calls)
		}

		refusing.afterCommitFn = func(*gorm.DB, func()) error { return nil }
		if err := refusing.afterCommit(tx, func() {}); err != nil {
			t.Errorf("afterCommit scripted to answer nil = %v", err)
		}
		if refusing.registered() != 1 || refusing.pending() != 1 {
			t.Errorf("an accepted function: registered %d and pending %d, want 1 and 1", refusing.registered(), refusing.pending())
		}
	})

	t.Run("a function registered while others run waits for the next run", func(t *testing.T) {
		var nested fakeChanges
		var order []string
		err := inTransact(func(tx *gorm.DB) error {
			return nested.afterCommit(tx, func() {
				order = append(order, "outer")
				err := inTransact(func(tx *gorm.DB) error {
					return nested.afterCommit(tx, func() { order = append(order, "inner") })
				})
				if err != nil {
					t.Errorf("registering from a running function: %v", err)
				}
			})
		})
		if err != nil {
			t.Fatalf("afterCommit: %v", err)
		}
		if n := nested.runPending(); n != 1 || !slices.Equal(order, []string{"outer"}) {
			t.Fatalf("first run ran %d (%v), want only outer", n, order)
		}
		if nested.pending() != 1 {
			t.Errorf("%d pending, want the inner function held", nested.pending())
		}
		if n := nested.runPending(); n != 1 || !slices.Equal(order, []string{"outer", "inner"}) {
			t.Errorf("second run ran %d (%v), want inner", n, order)
		}
	})

	t.Run("concurrent registration", func(t *testing.T) {
		var parallel fakeChanges
		var mu sync.Mutex
		ran := 0
		err := inTransact(func(tx *gorm.DB) error {
			concurrently(concurrentCalls, func(int) {
				_ = parallel.afterCommit(tx, func() {
					mu.Lock()
					defer mu.Unlock()
					ran++
				})
			})
			return nil
		})
		if err != nil {
			t.Fatalf("transact: %v", err)
		}
		if parallel.registered() != concurrentCalls || parallel.ran() != 0 {
			t.Fatalf("registered %d and ran %d, want %d and 0", parallel.registered(), parallel.ran(), concurrentCalls)
		}
		concurrently(2, func(int) { parallel.runPending() })
		if ran != concurrentCalls || parallel.ran() != concurrentCalls {
			t.Errorf("ran %d functions (counted %d), want %d, each once", ran, parallel.ran(), concurrentCalls)
		}
	})
}

// TestFakeChangesRefusesRegistrationOutsideTransact checks that an unscripted
// fakeChanges judges a registration as the real seam does: only a transaction
// manager.transact opened takes it.
func TestFakeChangesRefusesRegistrationOutsideTransact(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		m := tm.m
		ctx := tm.seeded(t)
		fn := func() {}

		refused := func(t *testing.T, c *fakeChanges, what string, tx *gorm.DB) {
			t.Helper()
			err := c.afterCommit(tx, fn)
			if err == nil {
				t.Errorf("afterCommit on %s answered nil", what)
			} else if !errors.Is(err, errCommitActionOutsideTransact) {
				t.Errorf("afterCommit on %s = %v, want errCommitActionOutsideTransact", what, err)
			}
			if c.registered() != 0 || c.pending() != 0 {
				t.Errorf("afterCommit on %s was held: registered %d, pending %d, want 0 and 0",
					what, c.registered(), c.pending())
			}
		}

		t.Run("a nil handle", func(t *testing.T) {
			refused(t, &fakeChanges{}, "a nil handle", nil)
		})
		t.Run("the manager's database handle", func(t *testing.T) {
			refused(t, &fakeChanges{}, "the manager's handle", m.db)
		})
		t.Run("a transaction transact did not open", func(t *testing.T) {
			c := &fakeChanges{}
			err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				refused(t, c, "a plain transaction", tx)
				return nil
			})
			if err != nil {
				t.Fatalf("plain transaction: %v", err)
			}
		})
		t.Run("a transaction transact opened", func(t *testing.T) {
			c := &fakeChanges{}
			err := m.transact(ctx, func(tx *gorm.DB) error {
				if err := c.afterCommit(tx, fn); err != nil {
					t.Errorf("afterCommit inside transact = %v, want nil", err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("transact: %v", err)
			}
			if c.registered() != 1 || c.pending() != 1 {
				t.Errorf("registered %d and pending %d, want 1 and 1", c.registered(), c.pending())
			}
		})
		t.Run("an ended transaction", func(t *testing.T) {
			c := &fakeChanges{}
			var late *gorm.DB
			if err := m.transact(ctx, func(tx *gorm.DB) error { late = tx; return nil }); err != nil {
				t.Fatalf("transact: %v", err)
			}
			refused(t, c, "a transaction that has ended", late)
		})
	})
}

func TestTestKindsAnswerAsScripted(t *testing.T) {
	ctx := t.Context()
	support := credential.Support{Tenant: "acme"}
	state := map[string][]byte{"refresh": []byte("original")}
	params := map[string]string{"scope": "read"}

	t.Run("shared renewer", func(t *testing.T) {
		r := newSharedRenewer()
		if r.PerHolder() {
			t.Error("a shared renewer reports PerHolder")
		}
		first, err := r.Renew(ctx, support, state, params)
		if err != nil {
			t.Fatalf("Renew: %v", err)
		}
		second, err := r.Renew(ctx, support, first.State, nil)
		if err != nil {
			t.Fatalf("Renew: %v", err)
		}
		if string(first.Fields["token"]) != "value-1" || string(second.Fields["token"]) != "value-2" {
			t.Errorf("tokens %q and %q, want value-1 and value-2", first.Fields["token"], second.Fields["token"])
		}
		if string(first.State["refresh"]) != "state-1" || string(second.State["refresh"]) != "state-2" {
			t.Errorf("states %q and %q, want state-1 and state-2: a shared value's state changes on renewal",
				first.State["refresh"], second.State["refresh"])
		}
		calls := r.renewCalls.all()
		if len(calls) != 2 || string(calls[0].State["refresh"]) != "original" || calls[0].Params["scope"] != "read" ||
			calls[0].Support.Tenant != "acme" || string(calls[1].State["refresh"]) != "state-1" || calls[1].Params != nil {
			t.Errorf("renew calls %+v", calls)
		}
		state["refresh"][0] = 'X'
		if string(r.renewCalls.all()[0].State["refresh"]) != "original" {
			t.Error("a recorded call changed when the caller changed the state it passed")
		}
		state["refresh"][0] = 'o'
	})

	t.Run("per-holder renewer", func(t *testing.T) {
		r := newPerHolderRenewer()
		if !r.PerHolder() {
			t.Error("a per-holder renewer does not report PerHolder")
		}
		got, err := r.Renew(ctx, support, state, params)
		if err != nil || string(got.Fields["token"]) != "value-1" || len(got.State) != 0 {
			t.Errorf("Renew = %+v, %v, want a value and no state", got, err)
		}
	})

	t.Run("scripted renewer", func(t *testing.T) {
		issued := time.Unix(1_700_000_000, 0)
		expires := issued.Add(time.Hour)
		deadline := issued.Add(24 * time.Hour)
		ok := credential.Renewed{
			Fields:    map[string][]byte{"token": []byte("t")},
			IssuedAt:  issued,
			ExpiresAt: expires,
			State:     map[string][]byte{"refresh": []byte("next")},
			Account:   "bob@example.com",
			Deadline:  &deadline,
		}
		r := newScriptedRenewer(false,
			renewSucceeds(ok), renewRejected(), renewBadParams(), renewTransient())
		got, err := r.Renew(ctx, support, state, params)
		if err != nil || !got.IssuedAt.Equal(issued) || !got.ExpiresAt.Equal(expires) || got.Account != "bob@example.com" ||
			got.Deadline == nil || !got.Deadline.Equal(deadline) || string(got.State["refresh"]) != "next" {
			t.Errorf("first outcome = %+v, %v, want the scripted result", got, err)
		}
		if _, err = r.Renew(ctx, support, state, params); !errors.Is(err, credential.ErrRejected) {
			t.Errorf("second outcome = %v, want ErrRejected", err)
		}
		if _, err = r.Renew(ctx, support, state, params); !errors.Is(err, credential.ErrBadParams) {
			t.Errorf("third outcome = %v, want ErrBadParams", err)
		}
		_, err = r.Renew(ctx, support, state, params)
		if !errors.Is(err, errTransient) || errors.Is(err, credential.ErrRejected) || errors.Is(err, credential.ErrBadParams) {
			t.Errorf("fourth outcome = %v, want a transient failure that matches no sentinel", err)
		}
		if _, err = r.Renew(ctx, support, state, params); !errors.Is(err, errTransient) {
			t.Errorf("an exhausted script answered %v, want the last outcome again", err)
		}

		r.setScript(renewSucceeds(ok))
		if got, err = r.Renew(ctx, support, state, params); err != nil || got.Account != "bob@example.com" {
			t.Errorf("after setScript Renew = %+v, %v, want the new first outcome", got, err)
		}
		if n := r.renewCalls.count(); n != 6 {
			t.Errorf("recorded %d Renew calls, want 6", n)
		}

		boom := errors.New("boom")
		r.renewFn = func(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
			return credential.Renewed{}, boom
		}
		if _, err = r.Renew(ctx, support, state, params); !errors.Is(err, boom) {
			t.Errorf("Renew with renewFn = %v, want boom", err)
		}
	})

	t.Run("revoke and discard", func(t *testing.T) {
		r := newSharedRenewer()
		fields := map[string][]byte{"token": []byte("t")}
		if err := r.Revoke(ctx, support, state, fields); err != nil {
			t.Errorf("unscripted Revoke = %v, want nil", err)
		}
		if err := r.Discard(ctx, support, state, nil); err != nil {
			t.Errorf("unscripted Discard = %v, want nil", err)
		}
		boom := errors.New("boom")
		r.revokeFn = func(context.Context, credential.Support, map[string][]byte, map[string][]byte) error { return boom }
		r.discardFn = func(context.Context, credential.Support, map[string][]byte, map[string][]byte) error { return boom }
		if err := r.Revoke(ctx, support, state, fields); !errors.Is(err, boom) {
			t.Errorf("scripted Revoke = %v, want boom", err)
		}
		if err := r.Discard(ctx, support, state, fields); !errors.Is(err, boom) {
			t.Errorf("scripted Discard = %v, want boom", err)
		}
		revokes, discards := r.revokeCalls.all(), r.discardCalls.all()
		if len(revokes) != 2 || string(revokes[0].Fields["token"]) != "t" || string(revokes[0].State["refresh"]) != "original" {
			t.Errorf("Revoke calls %+v", revokes)
		}
		if len(discards) != 2 || discards[0].Value != nil || string(discards[1].Value["token"]) != "t" {
			t.Errorf("Discard calls %+v", discards)
		}
	})

	t.Run("directory kind", func(t *testing.T) {
		k := newTestDirKind()
		var dir credential.Dir
		if got := k.Files(); len(got) != 0 {
			t.Errorf("unscripted Files = %v, want none", got)
		}
		if got, err := k.Inspect(dir); err != nil || got.Login != credential.LoginUsable {
			t.Errorf("unscripted Inspect = %+v, %v, want a usable login", got, err)
		}
		release, err := k.Lock(ctx, dir)
		if err != nil || release == nil {
			t.Fatalf("unscripted Lock = %v, %v", release != nil, err)
		}
		release()
		if err = k.Refresh(ctx, support, dir, nil, credential.RunSpec{}); err != nil {
			t.Errorf("unscripted Refresh = %v, want nil", err)
		}
		if k.IdleAfter() != 0 || k.NeedsRunner() {
			t.Error("unscripted IdleAfter or NeedsRunner answered a non-zero value")
		}
		if k.releaseCalls.count() != 1 {
			t.Errorf("the default release was recorded %d times, want 1", k.releaseCalls.count())
		}

		boom := errors.New("boom")
		deadline := time.Unix(1_700_000_000, 0)
		k.files = []string{"auth.json"}
		k.idleAfter = 6 * time.Hour
		k.needsRunner = true
		k.inspectFn = func(credential.Dir) (credential.DirState, error) {
			return credential.DirState{Login: credential.LoginDead, Stale: true, Account: "bob", Deadline: &deadline}, nil
		}
		released := 0
		k.lockFn = func(context.Context, credential.Dir) (func(), error) { return func() { released++ }, boom }
		runner := &fakeRunner{}
		k.refreshFn = func(_ context.Context, _ credential.Support, _ credential.Dir, run credential.Runner, spec credential.RunSpec) error {
			if run != credential.Runner(runner) || spec.Image != "tool:1" {
				t.Errorf("refreshFn got %v and image %q", run, spec.Image)
			}
			return boom
		}
		if got := k.Files(); !slices.Equal(got, []string{"auth.json"}) {
			t.Errorf("Files = %v", got)
		}
		got, err := k.Inspect(dir)
		if err != nil || got.Login != credential.LoginDead || !got.Stale || got.Account != "bob" || got.Deadline == nil {
			t.Errorf("scripted Inspect = %+v, %v", got, err)
		}
		release, err = k.Lock(ctx, dir)
		if !errors.Is(err, boom) {
			t.Errorf("scripted Lock error = %v, want boom", err)
		}
		release()
		if released != 1 {
			t.Errorf("the scripted release ran %d times, want 1", released)
		}
		if err = k.Refresh(ctx, support, dir, runner, credential.RunSpec{Image: "tool:1"}); !errors.Is(err, boom) {
			t.Errorf("scripted Refresh = %v, want boom", err)
		}
		if k.IdleAfter() != 6*time.Hour || !k.NeedsRunner() {
			t.Error("IdleAfter and NeedsRunner do not answer their fields")
		}
		refreshes := k.refreshCalls.all()
		if len(refreshes) != 2 || refreshes[1].Spec.Image != "tool:1" || refreshes[1].Runner != credential.Runner(runner) ||
			refreshes[1].Support.Tenant != "acme" {
			t.Errorf("Refresh calls %+v", refreshes)
		}
		if k.filesCalls.count() != 2 || k.inspectCalls.count() != 2 || k.lockCalls.count() != 2 ||
			k.idleAfterCalls.count() != 2 || k.needsRunnerCalls.count() != 2 {
			t.Errorf("calls recorded: Files %d, Inspect %d, Lock %d, IdleAfter %d, NeedsRunner %d; want 2 each",
				k.filesCalls.count(), k.inspectCalls.count(), k.lockCalls.count(),
				k.idleAfterCalls.count(), k.needsRunnerCalls.count())
		}
	})

	t.Run("signer", func(t *testing.T) {
		g := newTestSigner()
		owner := credential.Owner{}
		fields := map[string][]byte{"key": []byte("k")}
		req := credential.SignRequest{Key: []byte("pub"), Data: []byte("data"), Flags: 2}
		if err := g.Check(ctx, support, owner, fields); err != nil {
			t.Errorf("unscripted Check = %v, want nil", err)
		}
		if reason, usable := g.Available(ctx, support, state); reason != "" || !usable {
			t.Errorf("unscripted Available = %q, %v, want it usable", reason, usable)
		}
		if keys, err := g.Keys(ctx, support, state); keys != nil || err != nil {
			t.Errorf("unscripted Keys = %v, %v", keys, err)
		}
		if sig, err := g.Sign(ctx, support, state, req); sig != nil || err != nil {
			t.Errorf("unscripted Sign = %v, %v", sig, err)
		}

		boom := errors.New("boom")
		g.checkFn = func(context.Context, credential.Support, credential.Owner, map[string][]byte) error { return boom }
		g.availableFn = func(context.Context, credential.Support, map[string][]byte) (credential.Reason, bool) {
			return credential.ReasonProviderMissing, false
		}
		g.keysFn = func(context.Context, credential.Support, map[string][]byte) ([]credential.PublicKey, error) {
			return []credential.PublicKey{{Blob: []byte("pub"), Comment: "work"}}, nil
		}
		g.signFn = func(_ context.Context, _ credential.Support, _ map[string][]byte, r credential.SignRequest) ([]byte, error) {
			if string(r.Data) != "data" || r.Flags != 2 {
				t.Errorf("signFn got %q and flags %d", r.Data, r.Flags)
			}
			return []byte("sig"), nil
		}
		if err := g.Check(ctx, support, owner, fields); !errors.Is(err, boom) {
			t.Errorf("scripted Check = %v, want boom", err)
		}
		if reason, usable := g.Available(ctx, support, state); reason != credential.ReasonProviderMissing || usable {
			t.Errorf("scripted Available = %q, %v", reason, usable)
		}
		if keys, err := g.Keys(ctx, support, state); err != nil || len(keys) != 1 || keys[0].Comment != "work" {
			t.Errorf("scripted Keys = %+v, %v", keys, err)
		}
		if sig, err := g.Sign(ctx, support, state, req); err != nil || string(sig) != "sig" {
			t.Errorf("scripted Sign = %q, %v", sig, err)
		}
		if checks := g.checkCalls.all(); len(checks) != 2 || string(checks[1].Fields["key"]) != "k" || checks[1].Support.Tenant != "acme" {
			t.Errorf("Check calls %+v", checks)
		}
		if g.availableCalls.count() != 2 || g.keysCalls.count() != 2 {
			t.Errorf("recorded %d Available and %d Keys calls, want 2 each", g.availableCalls.count(), g.keysCalls.count())
		}
		if signs := g.signCalls.all(); len(signs) != 2 || string(signs[1].Request.Key) != "pub" || string(signs[1].State["refresh"]) != "original" {
			t.Errorf("Sign calls %+v", signs)
		}
	})

	t.Run("resources", func(t *testing.T) {
		renewer := newSharedRenewer()
		dirs := newTestDirKind()
		signer := newTestSigner()
		cases := []struct {
			res  core.Resource[credential.Kind]
			name string
			form credential.Form
		}{
			{renewerResource("rk", renewer), "rk", credential.FormValue},
			{dirResource("dk", dirs), "dk", credential.FormDirectory},
			{signerResource("sk", signer), "sk", credential.FormSigning},
		}
		for _, c := range cases {
			if c.res.Module != testKindsModule || c.res.Value.Name != c.name || c.res.Value.Form != c.form {
				t.Errorf("resource %+v, want module %q, kind %q, form %q", c.res, testKindsModule, c.name, c.form)
			}
		}
		if cases[0].res.Value.Renewer != credential.Renewer(renewer) || cases[1].res.Value.Dir != credential.DirKind(dirs) ||
			cases[2].res.Value.Signer != credential.Signer(signer) {
			t.Error("a resource does not carry the implementation it was given")
		}
	})

	t.Run("concurrent calls", func(t *testing.T) {
		r := newSharedRenewer()
		k := newTestDirKind()
		g := newTestSigner()
		concurrently(concurrentCalls, func(int) {
			_, _ = r.Renew(ctx, support, state, params)
			_, _ = k.Inspect(nil)
			_, _ = g.Keys(ctx, support, state)
		})
		if r.renewCalls.count() != concurrentCalls || k.inspectCalls.count() != concurrentCalls || g.keysCalls.count() != concurrentCalls {
			t.Errorf("concurrent calls recorded %d, %d and %d, want %d each",
				r.renewCalls.count(), k.inspectCalls.count(), g.keysCalls.count(), concurrentCalls)
		}
	})
}

func TestNewTestManagerSwapsSeams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("defaults", func(t *testing.T) {
			shared := newSharedRenewer()
			tree := newTestDirKind()
			signer := newTestSigner()
			tm := newTestManager(t, e, withKinds(
				renewerResource("shared", shared),
				dirResource("tree", tree),
				signerResource("signing", signer),
				// The built-in kinds are declared without an implementation.
				core.Resource[credential.Kind]{Module: "builtin", Value: credential.Kind{Name: "oauth", Form: credential.FormValue}},
				core.Resource[credential.Kind]{Module: "builtin", Value: credential.Kind{Name: "ssh-key", Form: credential.FormSigning}},
				core.Resource[credential.Kind]{Module: "builtin", Value: credential.Kind{Name: "ssh-agent", Form: credential.FormSigning}},
			))
			m := tm.m

			if tm.renewer == nil || m.renewer != renewer(tm.renewer) {
				t.Error("the renewer was not replaced by a fakeRenewer")
			}
			if tm.revoker == nil || m.revoker != revoker(tm.revoker) {
				t.Error("the revoker was not replaced by a fakeRevoker")
			}
			if tm.changes == nil || m.changes != changes(tm.changes) {
				t.Error("the changes seam was not replaced by a fakeChanges")
			}
			if tm.dirs == nil || m.dirs != dirStore(tm.dirs) {
				t.Error("the directory store was not replaced by a fakeDirStore")
			}
			if tm.deleter == nil || m.deleter != deleter(tm.deleter) {
				t.Error("the deleter was not replaced by a fakeDeleter")
			}
			if tm.oauth == nil || m.oauth != credential.Renewer(tm.oauth) {
				t.Error("the oauth renewer was not replaced by a testRenewer")
			}
			if tm.sshKey == nil || m.sshKey != credential.Signer(tm.sshKey) ||
				tm.sshAgent == nil || m.sshAgent != credential.Signer(tm.sshAgent) || tm.sshKey == tm.sshAgent {
				t.Error("the ssh-key and ssh-agent signers were not replaced by two separate testSigners")
			}
			if tm.tunables == nil || m.tunables != tunables(tm.tunables) {
				t.Error("the tunables are not a fakeTunables")
			}
			if tm.manual == nil || m.clock != clock.Clock(tm.manual) || !tm.manual.Now().Equal(testEpoch) {
				t.Errorf("the clock is %v, want a manual clock at %v", m.clock.Now(), testEpoch)
			}
			if m.catalog == nil || m.txCatalog == nil {
				t.Errorf("the catalogs are not both set: %v, %v", m.catalog, m.txCatalog)
			}
			if m.runner != nil || len(m.listeners) != 0 || m.outbox != nil || m.audit != nil {
				t.Errorf("the runner, listeners, outbox or audit is set without an option")
			}

			if k, ok := m.kinds.lookup("shared"); !ok || k.Renewer != credential.Renewer(shared) {
				t.Errorf("the shared kind carries %v, want the renewer it was declared with", k.Renewer)
			}
			if k, ok := m.kinds.lookup("tree"); !ok || k.Dir != credential.DirKind(tree) {
				t.Errorf("the tree kind carries %v, want the directory kind it was declared with", k.Dir)
			}
			if k, ok := m.kinds.lookup("signing"); !ok || k.Signer != credential.Signer(signer) {
				t.Errorf("the signing kind carries %v, want the signer it was declared with", k.Signer)
			}
			if k, ok := m.kinds.lookup("oauth"); !ok || k.Renewer != credential.Renewer(tm.oauth) {
				t.Errorf("the oauth kind carries %v, want the test renewer", k.Renewer)
			}
			if k, ok := m.kinds.lookup("ssh-key"); !ok || k.Signer != credential.Signer(tm.sshKey) {
				t.Errorf("the ssh-key kind carries %v, want its test signer", k.Signer)
			}
			if k, ok := m.kinds.lookup("ssh-agent"); !ok || k.Signer != credential.Signer(tm.sshAgent) {
				t.Errorf("the ssh-agent kind carries %v, want its test signer", k.Signer)
			}
			var listed []string
			for _, k := range m.kinds.list() {
				listed = append(listed, k.Name)
			}
			if want := []string{"oauth", "shared", "signing", "ssh-agent", "ssh-key", "tree"}; !slices.Equal(listed, want) {
				t.Errorf("kinds.list = %v, want %v", listed, want)
			}

			ctx := tm.enter(t, "acme")
			target := renewTarget{tenant: "acme", credentialID: "c1"}
			if err := m.renewer.renew(ctx, target, renewBackground); err != nil {
				t.Errorf("renew through the seam = %v, want nil", err)
			}
			if got := tm.renewer.renewCalls.all(); len(got) != 1 || got[0].Target != target || got[0].Mode != renewBackground {
				t.Errorf("the double saw %+v, want the call through the manager", got)
			}
			if got := m.kinds.support(ctx, "shared", "acme", "").Now(); !got.Equal(testEpoch) {
				t.Errorf("Support.Now = %v, want the manual clock at %v", got, testEpoch)
			}
			tm.manual.Advance(time.Minute)
			if got := m.kinds.support(ctx, "shared", "acme", "").Now(); !got.Equal(testEpoch.Add(time.Minute)) {
				t.Errorf("Support.Now after Advance = %v, want a minute later", got)
			}
			if n := reclaimCount(t, m, tm.seeded(t)); n != 0 {
				t.Errorf("the migrated database holds %d reclaim rows, want none", n)
			}
		})

		t.Run("options", func(t *testing.T) {
			manual := clocktest.New(testEpoch.Add(time.Hour))
			tun := newFakeTunables()
			tun.RenewTimeout = 3 * time.Second
			runner := &fakeRunner{}
			first, second := &fakeListener{}, &fakeListener{}
			sink := &auditSink{}
			cfg := config{directoryRoot: "/credentials"}
			staging := stubOutbox{}
			tm := newTestManager(t, e, withClock(manual), withTunables(tun), withConfig(cfg),
				withRunner(runner), withListener(first), withListener(second), withOutbox(staging), withAudit(sink))
			m := tm.m

			if tm.manual != manual || m.clock != clock.Clock(manual) {
				t.Error("withClock did not supply the clock")
			}
			if tm.tunables != tun || m.tunables != tunables(tun) {
				t.Error("withTunables did not supply the tunables")
			}
			if m.cfg.directoryRoot != "/credentials" {
				t.Errorf("config directory root = %q", m.cfg.directoryRoot)
			}
			if m.runner != credential.Runner(runner) {
				t.Error("withRunner did not supply the runner")
			}
			if len(m.listeners) != 2 || m.listeners[0] != credential.Listener(first) || m.listeners[1] != credential.Listener(second) {
				t.Errorf("withListener did not add both listeners in order: %v", m.listeners)
			}
			if m.outbox != outbox.Outbox(staging) {
				t.Error("withOutbox did not supply the outbox")
			}
			if m.audit != audit.Audit(sink) {
				t.Error("withAudit did not supply the audit")
			}

			ctx := tm.seeded(t)
			err := m.transact(ctx, func(tx *gorm.DB) error {
				return m.writeAudit(ctx, tx, auditEntry{Action: auditValueRenewed, CredentialID: "c1"})
			})
			if err != nil {
				t.Fatalf("writeAudit inside transact: %v", err)
			}
			if n := len(sink.taken()); n != 0 {
				t.Fatalf("the audit row was written before the test ran the held functions (%d rows)", n)
			}
			if n := tm.changes.runPending(); n != 1 {
				t.Fatalf("runPending ran %d functions, want the one audit registration", n)
			}
			if got := sink.forAction(auditValueRenewed); len(got) != 1 || got[0].Detail["credential_id"] != "c1" {
				t.Errorf("the audit sink holds %+v, want one value.renewed row for c1", got)
			}

			other := newTestManager(t, e, withClock(clock.Real()), withTunables(stubTunables{}))
			if other.manual != nil || other.tunables != nil {
				t.Errorf("a clock or tunables that are not the doubles were recorded as doubles: %v, %v", other.manual, other.tunables)
			}
			if other.m.tunables != tunables(stubTunables{}) {
				t.Error("withTunables did not supply a tunables that is not a fakeTunables")
			}
		})

		t.Run("real constructors", func(t *testing.T) {
			tm := newTestManager(t, e, withRealConstructors("newChanges", "newSSHKeySigner"))
			m := tm.m
			if tm.changes != nil || m.changes == nil {
				t.Errorf("newChanges was not kept: double %v, seam %v", tm.changes, m.changes)
			}
			if _, isFake := m.changes.(*fakeChanges); isFake {
				t.Error("the kept changes seam is a fakeChanges")
			}
			if tm.sshKey != nil || m.sshKey == nil {
				t.Errorf("newSSHKeySigner was not kept: double %v, signer %v", tm.sshKey, m.sshKey)
			}
			if _, isFake := m.sshKey.(*testSigner); isFake {
				t.Error("the kept ssh-key signer is a testSigner")
			}
			if tm.renewer == nil || tm.revoker == nil || tm.dirs == nil || tm.deleter == nil ||
				tm.oauth == nil || tm.sshAgent == nil {
				t.Error("a seam that was not kept was not replaced")
			}

			all := newTestManager(t, e, withRealConstructors(
				"newRenewer", "newRevoker", "newChanges", "newDirStore", "newDeleter",
				"newOAuthRenewer", "newSSHKeySigner", "newSSHAgentSigner"))
			if all.renewer != nil || all.revoker != nil || all.changes != nil || all.dirs != nil || all.deleter != nil ||
				all.oauth != nil || all.sshKey != nil || all.sshAgent != nil {
				t.Error("a double was installed although every constructor was kept")
			}
			if all.m.renewer == nil || all.m.revoker == nil || all.m.changes == nil || all.m.dirs == nil ||
				all.m.deleter == nil || all.m.oauth == nil || all.m.sshKey == nil || all.m.sshAgent == nil {
				t.Error("a kept seam is nil")
			}
		})
	})
}
