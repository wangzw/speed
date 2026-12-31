package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	resumeImage       = "docker.io/library/alpine:3.20"
	resumeOtherTenant = tenant.ID("globex")
)

var resumeSupervisors = map[string][]byte{"amd64": []byte("supervisor-bytes")}

// resumeFixture is a manager over a real database with a fake leaser, fake
// slots and a fake runtime.
type resumeFixture struct {
	m        *manager
	database sandboxDatabase
	runtime  *fakeRuntime
	leaser   *fakeLeaser
	slots    *fakeSlots
	calls    *fakeCallsServer
	outbox   *fakeTxOutbox
	reader   *metric.ManualReader
	ctx      context.Context
	other    context.Context
	next     int
}

func newResumeFixture(t *testing.T, e engine) *resumeFixture {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	runtime := &fakeRuntime{}
	runtime.setCapabilities(sandbox.Capabilities{Isolation: true})
	cfg := declarationTestConfig(t, false, resumeImage)
	cfg.Supervisors = resumeSupervisors
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  runtime,
		Tunables: newFakeTunables(),
		Config:   cfg,
		Meter:    meter,
		Catalog:  database.roster,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	f := &resumeFixture{
		m:        m,
		database: database,
		runtime:  runtime,
		leaser:   &fakeLeaser{db: m.db, lock: m.stmts.Lock != ""},
		slots:    &fakeSlots{},
		calls:    &fakeCallsServer{},
		reader:   reader,
		ctx:      database.enter(t, string(tablesTestTenant)),
		other:    database.enter(t, string(resumeOtherTenant)),
	}
	m.leases = f.leaser
	m.slots = f.slots
	m.calls = f.calls
	return f
}

// seed inserts a suspended sandbox row of the tenant and returns its ID.
func (f *resumeFixture) seed(t *testing.T, owner tenant.ID, edit func(*sandboxRow)) string {
	t.Helper()
	f.next++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next)
	row := tablesSandboxRow(t, id, tablesDeclaration())
	row.TenantID = owner
	row.IdempotencyKey = nil
	row.State = rowStateSuspended
	row.SuspendReason = string(sandbox.SuspendForced)
	at := int64(1_700_000_050_000)
	row.SuspendedAt = &at
	row.Generation = 4
	if edit != nil {
		edit(&row)
	}
	if err := f.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding sandbox %s: %v", id, err)
	}
	return id
}

func (f *resumeFixture) stored(t *testing.T, id string) sandboxRow {
	t.Helper()
	var row sandboxRow
	if err := f.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading sandbox %s: %v", id, err)
	}
	return row
}

func (f *resumeFixture) setConfig(t *testing.T, allowRoot bool, images ...string) {
	t.Helper()
	cfg := declarationTestConfig(t, allowRoot, images...)
	cfg.Supervisors = resumeSupervisors
	f.m.cfg = cfg
}

func (f *resumeFixture) operations(t *testing.T, outcome string) int64 {
	t.Helper()
	sum, ok := collected(t, f.reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("sandbox.operations is not an int64 sum")
	}
	for _, p := range sum.DataPoints {
		op, _ := p.Attributes.Value("operation")
		out, _ := p.Attributes.Value("outcome")
		if op.AsString() == "Resume" && out.AsString() == outcome {
			return p.Value
		}
	}
	return 0
}

func (f *resumeFixture) ensureDurations(t *testing.T) uint64 {
	t.Helper()
	hist, ok := collected(t, f.reader, "sandbox.runtime.duration").Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatal("sandbox.runtime.duration is not a float64 histogram")
	}
	var n uint64
	for _, p := range hist.DataPoints {
		if op, _ := p.Attributes.Value("operation"); op.AsString() == "ensure" {
			n += p.Count
		}
	}
	return n
}

// declared is the columns that hold a sandbox's declaration.
type resumeDeclared struct {
	Image                                      string
	UID, GID                                   int64
	Mounts, Env, Ports, Limits, DeclaredLimits string
	Isolated                                   bool
}

func declaredOf(r sandboxRow) resumeDeclared {
	return resumeDeclared{r.Image, r.UID, r.GID, r.Mounts, r.Env, r.Ports, r.Limits, r.DeclaredLimits, r.Isolated}
}

func wantNoEnsure(t *testing.T, f *resumeFixture) {
	t.Helper()
	if n := len(f.runtime.ensureCalls.all()); n != 0 {
		t.Errorf("Ensure was called %d times, want none", n)
	}
}

// TestResumeSuspendedSandbox checks that resuming a suspended sandbox takes a
// slot, ensures the instance from the stored declaration and leaves it running
// with the ports Ensure returned.
func TestResumeSuspendedSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		id := f.seed(t, tablesTestTenant, nil)
		before := f.stored(t, id)
		want := []sandbox.PublishedPort{{Port: 8080, Protocol: sandbox.TCP, Host: "10.0.0.1", HostPort: 40000}}
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Ports: want}, nil
		}

		if err := f.m.Resume(f.ctx, id); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}

		after := f.stored(t, id)
		if after.State != rowStateRunning {
			t.Errorf("state = %q, want running", after.State)
		}
		if declaredOf(after) != declaredOf(before) {
			t.Errorf("declaration columns changed: %+v, want %+v", declaredOf(after), declaredOf(before))
		}
		view, err := f.m.Get(f.ctx, id)
		if err != nil {
			t.Fatalf("Get failed: %v", err)
		}
		if !reflect.DeepEqual(view.Published, want) {
			t.Errorf("Published = %+v, want %+v", view.Published, want)
		}
		if occupied := f.slots.occupyCalls.all(); len(occupied) != 1 || occupied[0].TenantID != string(tablesTestTenant) {
			t.Errorf("occupy calls = %+v, want one for %s", occupied, tablesTestTenant)
		}
		calls := f.runtime.ensureCalls.all()
		if len(calls) != 1 {
			t.Fatalf("Ensure called %d times, want once", len(calls))
		}
		inst := calls[0]
		d := tablesDeclaration()
		if inst.Generation != before.Generation+1 {
			t.Errorf("Generation = %d, want the lease's %d", inst.Generation, before.Generation+1)
		}
		if inst.SandboxID != id || inst.Image != d.Image || inst.User != d.User || inst.Isolated != d.Isolated {
			t.Errorf("instance = %+v, want the stored declaration", inst)
		}
		if !reflect.DeepEqual(inst.Mounts, d.Mounts) || !reflect.DeepEqual(inst.Env, d.Env) ||
			!reflect.DeepEqual(inst.Ports, d.Ports) || inst.Limits != tablesEffectiveLimits() {
			t.Errorf("instance = %+v, want the stored mounts, env, ports and limits", inst)
		}
		if !reflect.DeepEqual(inst.Supervisor, resumeSupervisors) {
			t.Errorf("Supervisor = %v, want %v", inst.Supervisor, resumeSupervisors)
		}
		if got := f.operations(t, "ok"); got != 1 {
			t.Errorf("Resume ok operations = %d, want 1", got)
		}
		if got := f.ensureDurations(t); got != 1 {
			t.Errorf("ensure durations = %d, want 1", got)
		}
	})
}

// TestResumeEmptyAddressesAreWritten checks that a resume whose Ensure
// publishes no ports still records an empty published list and does not leave
// it unwritten.
func TestResumeEmptyAddressesAreWritten(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		id := f.seed(t, tablesTestTenant, nil)
		if err := f.m.Resume(f.ctx, id); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}
		stored := f.stored(t, id)
		if stored.Published == nil || *stored.Published != "[]" {
			t.Errorf("published = %v, want the written empty list", stored.Published)
		}
	})
}

// TestResumeRunningSandboxOnlyEnsures checks that resuming a sandbox that is
// already running takes no slot and skips the image check, only re-ensuring the
// instance and refreshing its published ports.
func TestResumeRunningSandboxOnlyEnsures(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		stale := `[{"Port":1,"Protocol":"tcp","Host":"old","HostPort":2}]`
		id := f.seed(t, tablesTestTenant, func(r *sandboxRow) {
			r.State = rowStateRunning
			r.SuspendReason = ""
			r.SuspendedAt = nil
			r.Published = &stale
		})
		f.setConfig(t, false, "ghcr.io/acme/*")
		fresh := []sandbox.PublishedPort{{Port: 8080, Protocol: sandbox.TCP, Host: "10.0.0.2", HostPort: 41000}}
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Ports: fresh}, nil
		}

		if err := f.m.Resume(f.ctx, id); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}

		if n := len(f.slots.occupyCalls.all()); n != 0 {
			t.Errorf("occupy called %d times, want none", n)
		}
		if n := len(f.runtime.ensureCalls.all()); n != 1 {
			t.Errorf("Ensure called %d times, want once", n)
		}
		view, err := f.m.Get(f.ctx, id)
		if err != nil {
			t.Fatalf("Get failed: %v", err)
		}
		if view.State != sandbox.StateRunning || !reflect.DeepEqual(view.Published, fresh) {
			t.Errorf("state %q published %+v, want running with %+v", view.State, view.Published, fresh)
		}
	})
}

// TestResumeRevalidatesSuspended checks that resuming a suspended sandbox
// re-validates the image, root user and isolation against the current
// configuration, refusing with nothing changed, and succeeds once restored.
func TestResumeRevalidatesSuspended(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, f *resumeFixture)
		edit   func(*sandboxRow)
		want   error
	}{
		{
			name:   "image withdrawn",
			change: func(t *testing.T, f *resumeFixture) { f.setConfig(t, false, "ghcr.io/acme/*") },
			want:   sandbox.ErrImageNotAllowed,
		},
		{
			name: "root no longer allowed",
			edit: func(r *sandboxRow) { r.UID = 0 },
			want: sandbox.ErrInvalidRequest,
		},
		{
			name:   "isolation no longer provided",
			change: func(_ *testing.T, f *resumeFixture) { f.runtime.setCapabilities(sandbox.Capabilities{}) },
			want:   sandbox.ErrInvalidRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, tc.edit)
				if tc.change != nil {
					tc.change(t, f)
				}
				before := f.stored(t, id)

				err := f.m.Resume(f.ctx, id)
				if !errors.Is(err, tc.want) {
					t.Fatalf("Resume error = %v, want it to wrap %v", err, tc.want)
				}
				if after := f.stored(t, id); !reflect.DeepEqual(after, before) {
					t.Errorf("row changed: %+v, want %+v", after, before)
				}
				if n := len(f.slots.occupyCalls.all()); n != 0 {
					t.Errorf("occupy called %d times, want none", n)
				}
				wantNoEnsure(t, f)

				// Restoring the configuration lets the same sandbox resume.
				f.setConfig(t, true, resumeImage)
				f.runtime.setCapabilities(sandbox.Capabilities{Isolation: true})
				if err = f.m.Resume(f.ctx, id); err != nil {
					t.Fatalf("Resume after restoring the configuration failed: %v", err)
				}
				if got := f.stored(t, id).State; got != rowStateRunning {
					t.Errorf("state = %q, want running", got)
				}
			})
		})
	}
}

// TestResumeSlotRefusals checks that a quota or capacity refusal from the slot
// keeper is returned as is and leaves the row suspended without calling Ensure.
func TestResumeSlotRefusals(t *testing.T) {
	for _, refusal := range []error{sandbox.ErrQuotaExceeded, sandbox.ErrCapacityExceeded} {
		t.Run(refusal.Error(), func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, nil)
				before := f.stored(t, id)
				f.slots.occupyFn = func(context.Context, *gorm.DB, string) error { return refusal }

				err := f.m.Resume(f.ctx, id)
				if !errors.Is(err, refusal) {
					t.Fatalf("Resume error = %v, want %v", err, refusal)
				}
				if after := f.stored(t, id); !reflect.DeepEqual(after, before) {
					t.Errorf("row changed: %+v, want %+v", after, before)
				}
				wantNoEnsure(t, f)
				if got := f.operations(t, outcomeOf(refusal)); got != 1 {
					t.Errorf("Resume %s operations = %d, want 1", outcomeOf(refusal), got)
				}
			})
		})
	}
}

// TestResumeEnsureFailureUndoesOwnTransition checks that a failed Ensure
// returns the backend's sentinel error or runtime-unavailable and puts the
// sandbox back to suspended with its slot freed.
func TestResumeEnsureFailureUndoesOwnTransition(t *testing.T) {
	cases := []struct {
		name    string
		failure error
		want    error
	}{
		{"plain error", errors.New("the backend is down"), sandbox.ErrRuntimeUnavailable},
		{"sentinel", fmt.Errorf("%w: work", sandbox.ErrMountNotAllowed), sandbox.ErrMountNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, nil)
				before := f.stored(t, id)
				f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					return sandbox.EnsureResult{Ports: []sandbox.PublishedPort{{Port: 1}}}, tc.failure
				}

				err := f.m.Resume(f.ctx, id)
				if !errors.Is(err, tc.want) {
					t.Fatalf("Resume error = %v, want it to wrap %v", err, tc.want)
				}
				if errors.Is(tc.failure, sandbox.ErrMountNotAllowed) && err.Error() != tc.failure.Error() {
					t.Errorf("Resume error = %v, want the backend's error as is", err)
				}
				after := f.stored(t, id)
				if after.State != rowStateSuspended || after.Published != nil {
					t.Errorf("state %q published %v, want suspended with none", after.State, after.Published)
				}
				if after.SuspendReason != before.SuspendReason || !reflect.DeepEqual(after.SuspendedAt, before.SuspendedAt) {
					t.Errorf("suspend reason %q at %v, want %q at %v",
						after.SuspendReason, after.SuspendedAt, before.SuspendReason, before.SuspendedAt)
				}
				if n := len(f.slots.vacateCalls.all()); n != 1 {
					t.Errorf("vacate called %d times, want once", n)
				}
				if n := len(f.runtime.ensureCalls.all()); n != 1 {
					t.Errorf("Ensure called %d times, want once", n)
				}
			})
		})
	}
}

// TestResumeEnsureFailureOnRunningKeepsState checks that a failed Ensure on an
// already running sandbox returns runtime-unavailable and leaves its state,
// published ports and slot alone.
func TestResumeEnsureFailureOnRunningKeepsState(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		published := `[]`
		id := f.seed(t, tablesTestTenant, func(r *sandboxRow) {
			r.State = rowStateRunning
			r.SuspendReason = ""
			r.SuspendedAt = nil
			r.Published = &published
		})
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{}, errors.New("the backend is down")
		}

		err := f.m.Resume(f.ctx, id)
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Resume error = %v, want it to wrap ErrRuntimeUnavailable", err)
		}
		after := f.stored(t, id)
		if after.State != rowStateRunning || after.Published == nil || *after.Published != published {
			t.Errorf("state %q published %v, want running with %q", after.State, after.Published, published)
		}
		if n := len(f.slots.vacateCalls.all()); n != 0 {
			t.Errorf("vacate called %d times, want none", n)
		}
	})
}

// TestResumeBusyAndLeaseLost checks that a busy lease is returned as
// sandbox-busy before Ensure runs, and that a lease taken over before it is
// handed back is reported as sandbox-busy after Ensure ran.
func TestResumeBusyAndLeaseLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("acquire is busy", func(t *testing.T) {
			f := newResumeFixture(t, e)
			id := f.seed(t, tablesTestTenant, nil)
			f.leaser.acquireFn = func(context.Context, sandboxRef, leaseMode, string,
				func(*gorm.DB, *sandboxRow) error,
			) (heldLease, error) {
				return nil, sandbox.ErrSandboxBusy
			}
			if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Resume error = %v, want ErrSandboxBusy", err)
			}
			wantNoEnsure(t, f)
		})
		t.Run("release finds the lease taken over", func(t *testing.T) {
			f := newResumeFixture(t, e)
			id := f.seed(t, tablesTestTenant, nil)
			f.leaser.releaseFn = func(context.Context, *fakeHeldLease, func(*gorm.DB, *sandboxRow) error) error {
				return sandbox.ErrSandboxBusy
			}
			err := f.m.Resume(f.ctx, id)
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Resume error = %v, want it to match ErrSandboxBusy", err)
			}
			if n := len(f.runtime.ensureCalls.all()); n != 1 {
				t.Errorf("Ensure called %d times, want once", n)
			}
		})
	})
}

// TestResumeCanceledContextUndoes checks that cancelling the caller's context
// during Ensure returns the cancellation, undoes the transition and frees the
// slot.
func TestResumeCanceledContextUndoes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		id := f.seed(t, tablesTestTenant, nil)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		f.runtime.ensureFn = func(ensureCtx context.Context, _ sandbox.Instance) (sandbox.EnsureResult, error) {
			cancel()
			<-ensureCtx.Done()
			return sandbox.EnsureResult{}, ensureCtx.Err()
		}

		err := f.m.Resume(ctx, id)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Resume error = %v, want it to match context.Canceled", err)
		}
		if got := f.stored(t, id).State; got != rowStateSuspended {
			t.Errorf("state = %q, want the transition undone", got)
		}
		if n := len(f.slots.vacateCalls.all()); n != 1 {
			t.Errorf("vacate called %d times, want once", n)
		}
	})
}

// TestResumeNotFound checks that resuming an unknown, malformed, another
// tenant's or destroyed sandbox answers not-found, without calling Ensure or
// touching the other tenant's row.
func TestResumeNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		foreign := f.seed(t, resumeOtherTenant, nil)
		tombstone := f.seed(t, tablesTestTenant, func(r *sandboxRow) { r.State = rowStateDestroyed })
		for name, id := range map[string]string{
			"unknown":     "00000000-0000-4000-8000-ffffffffffff",
			"not a UUID":  "sbx",
			"other owner": foreign,
			"tombstone":   tombstone,
		} {
			if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("Resume of %s: error = %v, want ErrSandboxNotFound", name, err)
			}
		}
		wantNoEnsure(t, f)
		if got := f.stored(t, foreign).State; got != rowStateSuspended {
			t.Errorf("the other tenant's row is %q, want it untouched", got)
		}
	})
}

// TestResumeInTxRejectsUnexpectedState checks that the in-transaction resume
// step answers not-found for a row that is destroyed or in an unknown state,
// taking no slot and changing nothing.
func TestResumeInTxRejectsUnexpectedState(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		id := f.seed(t, tablesTestTenant, nil)
		before := f.stored(t, id)
		for _, state := range []string{rowStateDestroyed, "stopping"} {
			row := before
			row.State = state
			err := f.m.db.WithContext(tenant.CrossTenant(t.Context())).Transaction(func(tx *gorm.DB) error {
				_, inTxErr := f.m.resumeInTx(f.ctx, tx, string(tablesTestTenant), &row)
				return inTxErr
			})
			if !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Errorf("state %q: error = %v, want ErrSandboxNotFound", state, err)
			}
		}
		if n := len(f.slots.occupyCalls.all()); n != 0 {
			t.Errorf("occupy called %d times, want none", n)
		}
		if after := f.stored(t, id); !reflect.DeepEqual(after, before) {
			t.Errorf("row changed: %+v, want %+v", after, before)
		}
	})
}

// TestResumeReleasesWithCleanupContext checks that the lease is handed back
// under a fresh context that has a deadline even when the caller's
// context was cancelled during Ensure, so the resume still completes.
func TestResumeReleasesWithCleanupContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		id := f.seed(t, tablesTestTenant, nil)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			cancel()
			return sandbox.EnsureResult{}, nil
		}
		type released struct {
			err      error
			deadline bool
		}
		var seen []released
		f.leaser.releaseFn = func(rctx context.Context, h *fakeHeldLease, inTx func(*gorm.DB, *sandboxRow) error) error {
			_, ok := rctx.Deadline()
			seen = append(seen, released{err: rctx.Err(), deadline: ok})
			return h.release(rctx, inTx)
		}

		if err := f.m.Resume(ctx, id); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}
		if len(seen) != 1 {
			t.Fatalf("Release called %d times, want once", len(seen))
		}
		if seen[0].err != nil {
			t.Errorf("the Release context was done: %v", seen[0].err)
		}
		if !seen[0].deadline {
			t.Error("the Release context had no deadline, want exec-timeout")
		}
		if got := f.stored(t, id).State; got != rowStateRunning {
			t.Errorf("state = %q, want running", got)
		}
	})
}

// TestResumeStartsCallsAfterEnsure checks that Resume calls start once, with
// the tenant and the sandbox's identifier, after Ensure succeeded and the
// lease was handed back, for a suspended and for a running sandbox, and that a
// hand-back that fails calls it never.
func TestResumeStartsCallsAfterEnsure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name string
			edit func(*sandboxRow)
		}{
			{"suspended", nil},
			{"running", func(r *sandboxRow) {
				published := "[]"
				r.State = rowStateRunning
				r.SuspendReason = ""
				r.SuspendedAt = nil
				r.Published = &published
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, tc.edit)
				var seen []callsStartSnapshot
				f.calls.startFn = func(string, string) {
					seen = append(seen, callsStartSnapshot{
						ensures:  len(f.runtime.ensureCalls.all()),
						releases: len(f.leaser.releaseCalls.all()),
					})
				}
				if err := f.m.Resume(f.ctx, id); err != nil {
					t.Fatalf("Resume failed: %v", err)
				}
				want := []fakeCallsStart{{TenantID: string(tablesTestTenant), SandboxID: id}}
				if started := f.calls.startCalls.all(); !reflect.DeepEqual(started, want) {
					t.Errorf("start calls = %+v, want %+v", started, want)
				}
				if !reflect.DeepEqual(seen, []callsStartSnapshot{{ensures: 1, releases: 1}}) {
					t.Errorf("start ran after %+v, want one Ensure and one hand-back", seen)
				}
			})
		}
		t.Run("hand-back fails", func(t *testing.T) {
			f := newResumeFixture(t, e)
			id := f.seed(t, tablesTestTenant, nil)
			f.leaser.releaseFn = func(context.Context, *fakeHeldLease, func(*gorm.DB, *sandboxRow) error) error {
				return sandbox.ErrSandboxBusy
			}
			if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Resume error = %v, want ErrSandboxBusy", err)
			}
			if started := f.calls.startCalls.all(); len(started) != 0 {
				t.Errorf("start calls = %+v after a failed hand-back, want none", started)
			}
		})
	})
}

// TestResumeEnsureFailureStartsNoCalls checks that a Resume whose Ensure fails
// never calls start, whether it undid its own transition or left a running
// sandbox as it was, and that a Resume that finds nothing to resume does not
// either.
func TestResumeEnsureFailureStartsNoCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, running := range []bool{false, true} {
			name := "suspended"
			if running {
				name = "running"
			}
			t.Run(name, func(t *testing.T) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, func(r *sandboxRow) {
					if running {
						published := "[]"
						r.State = rowStateRunning
						r.SuspendReason = ""
						r.SuspendedAt = nil
						r.Published = &published
					}
				})
				f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					return sandbox.EnsureResult{}, errors.New("the backend is down")
				}
				if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("Resume error = %v, want ErrRuntimeUnavailable", err)
				}
				if started := f.calls.startCalls.all(); len(started) != 0 {
					t.Errorf("start calls = %+v after a failed Ensure, want none", started)
				}
			})
		}
		t.Run("missing sandbox", func(t *testing.T) {
			f := newResumeFixture(t, e)
			if err := f.m.Resume(f.ctx, "no-such-sandbox"); !errors.Is(err, sandbox.ErrSandboxNotFound) {
				t.Fatalf("Resume error = %v, want ErrSandboxNotFound", err)
			}
			if started := f.calls.startCalls.all(); len(started) != 0 {
				t.Errorf("start calls = %+v for a missing sandbox, want none", started)
			}
		})
	})
}

// assembleOutbox gives the fixture's manager a fake outbox.
func (f *resumeFixture) assembleOutbox(t *testing.T) *fakeTxOutbox {
	t.Helper()
	f.outbox = newFakeTxOutbox(t, f.m.db)
	f.m.outbox = f.outbox
	return f.outbox
}

// seedRunning edits a seeded row into a running one whose addresses are written.
func seedRunning(r *sandboxRow) {
	published := "[]"
	r.State = rowStateRunning
	r.SuspendReason = ""
	r.SuspendedAt = nil
	r.Published = &published
}

// wantResumedEvents fails the case unless the committed events of fake are
// exactly one resumed event per sandbox ID, in any order, each of the tenant and
// without a reason.
func wantResumedEvents(t *testing.T, fake *fakeTxOutbox, tenantID string, ids ...string) {
	t.Helper()
	var got []string
	for i, evt := range fake.staged(t) {
		if evt.Type != sandbox.EventStateResumed || evt.TenantID != tenantID {
			t.Errorf("event %d = type %q tenant %q, want %q of %q", i, evt.Type, evt.TenantID, sandbox.EventStateResumed, tenantID)
		}
		var payload sandbox.StateChanged
		if err := event.DecodePayload(evt.Payload, &payload); err != nil {
			t.Fatalf("decoding the payload of event %d: %v", i, err)
		}
		if payload.Reason != "" {
			t.Errorf("payload of event %d = %+v, want no reason", i, payload)
		}
		if fields, _ := event.PayloadFields(evt.Payload); len(fields) != 1 {
			t.Errorf("payload of event %d has fields %v, want only sandbox_id", i, fields)
		}
		got = append(got, payload.SandboxID)
	}
	want := slices.Clone(ids)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("resumed events are for sandboxes %v, want %v", got, want)
	}
}

// TestResumeStagesResumedEvent checks that a successful Resume of a suspended
// sandbox stages one resumed event with the row's published addresses in the
// same transaction, not before Ensure succeeded, and clears the pending mark.
func TestResumeStagesResumedEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		fake := f.assembleOutbox(t)
		id := f.seed(t, tablesTestTenant, nil)
		ports := []sandbox.PublishedPort{{Port: 8080, Protocol: sandbox.TCP, Host: "10.0.0.1", HostPort: 40000}}
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			if n := len(fake.staged(t)); n != 0 {
				t.Errorf("%d events were staged before Ensure returned, want none", n)
			}
			return sandbox.EnsureResult{Ports: ports}, nil
		}

		if err := f.m.Resume(f.ctx, id); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}

		wantResumedEvents(t, fake, string(tablesTestTenant), id)
		after := f.stored(t, id)
		if after.ResumePending || after.State != rowStateRunning || after.Published == nil {
			t.Errorf("row after Resume: pending %v, state %q, published %v; want cleared, running, written",
				after.ResumePending, after.State, after.Published)
		}
	})
}

// TestResumeStageFailureFailsResume checks that a resumed event that cannot be
// staged fails the hand-back as a whole: the addresses are not written and the
// pending mark stays, so reconciliation can finish the resume.
func TestResumeStageFailureFailsResume(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		fake := f.assembleOutbox(t)
		boom := errors.New("the outbox is down")
		fake.failWith(boom)
		id := f.seed(t, tablesTestTenant, seedRunning)
		published := "[]"
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Ports: []sandbox.PublishedPort{{Port: 1}}, Arch: "arm64"}, nil
		}

		err := f.m.Resume(f.ctx, id)
		if !errors.Is(err, boom) {
			t.Fatalf("Resume error = %v, want it to wrap the outbox error", err)
		}
		after := f.stored(t, id)
		if after.Published == nil || *after.Published != published || after.Arch != "" || !after.ResumePending {
			t.Errorf("row after the failed hand-back: published %v, arch %q, pending %v; want it as before with the mark",
				after.Published, after.Arch, after.ResumePending)
		}
		if n := len(fake.staged(t)); n != 0 {
			t.Errorf("%d events committed, want none", n)
		}
	})
}

// TestResumePendingSetBeforeEnsure checks that the pending mark is on the row
// while Ensure runs, for a suspended and for an already running sandbox.
func TestResumePendingSetBeforeEnsure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, edit := range map[string]func(*sandboxRow){"suspended": nil, "running": seedRunning} {
			t.Run(name, func(t *testing.T) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, edit)
				if f.stored(t, id).ResumePending {
					t.Fatal("the seeded row is already pending")
				}
				var during []bool
				f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					during = append(during, f.stored(t, id).ResumePending)
					return sandbox.EnsureResult{}, nil
				}
				if err := f.m.Resume(f.ctx, id); err != nil {
					t.Fatalf("Resume failed: %v", err)
				}
				if !reflect.DeepEqual(during, []bool{true}) {
					t.Errorf("resume_pending during Ensure = %v, want one reading of true", during)
				}
			})
		}
	})
}

// TestResumeRunningStagesResumedEvent checks that Resume of a sandbox that is
// already running stages the resumed event too.
func TestResumeRunningStagesResumedEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		fake := f.assembleOutbox(t)
		id := f.seed(t, tablesTestTenant, seedRunning)

		if err := f.m.Resume(f.ctx, id); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}
		wantResumedEvents(t, fake, string(tablesTestTenant), id)
		if f.stored(t, id).ResumePending {
			t.Error("the pending mark was not cleared")
		}
		if err := f.m.Resume(f.ctx, id); err != nil {
			t.Fatalf("second Resume failed: %v", err)
		}
		wantResumedEvents(t, fake, string(tablesTestTenant), id, id)
	})
}

// TestResumeUndoClearsPending checks that a failed Ensure after this call moved
// the row to running puts it back to suspended with no pending mark and stages
// nothing.
func TestResumeUndoClearsPending(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		fake := f.assembleOutbox(t)
		id := f.seed(t, tablesTestTenant, nil)
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: "arm64"}, errors.New("the backend is down")
		}

		if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Resume error = %v, want ErrRuntimeUnavailable", err)
		}
		after := f.stored(t, id)
		if after.State != rowStateSuspended || after.ResumePending || after.Arch != "" {
			t.Errorf("row after the undo: state %q pending %v arch %q; want suspended, not pending, no arch",
				after.State, after.ResumePending, after.Arch)
		}
		wantResumedEvents(t, fake, string(tablesTestTenant))
	})
}

// TestResumeFailureOnRunningKeepsPending checks that a failed Ensure on a row
// that was already running leaves its state alone and the pending mark set, and
// stages nothing.
func TestResumeFailureOnRunningKeepsPending(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		fake := f.assembleOutbox(t)
		id := f.seed(t, tablesTestTenant, seedRunning)
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: "arm64"}, errors.New("the backend is down")
		}

		if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("Resume error = %v, want ErrRuntimeUnavailable", err)
		}
		after := f.stored(t, id)
		if after.State != rowStateRunning || !after.ResumePending || after.Arch != "" {
			t.Errorf("row after the failure: state %q pending %v arch %q; want running, pending, no arch",
				after.State, after.ResumePending, after.Arch)
		}
		wantResumedEvents(t, fake, string(tablesTestTenant))
	})
}

// TestResumeLeaseLostStagesNothing checks that a hand-back that finds the lease
// taken over rolls back whole: no event, no architecture.
func TestResumeLeaseLostStagesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		fake := f.assembleOutbox(t)
		id := f.seed(t, tablesTestTenant, nil)
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			err := f.database.session(t).Exec(`UPDATE `+sandboxesTable+` SET generation = generation + 7 WHERE id = ?`, id).Error
			if err != nil {
				t.Errorf("taking the lease over: %v", err)
			}
			return sandbox.EnsureResult{Arch: "arm64"}, nil
		}

		if err := f.m.Resume(f.ctx, id); !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Fatalf("Resume error = %v, want ErrSandboxBusy", err)
		}
		wantResumedEvents(t, fake, string(tablesTestTenant))
		if after := f.stored(t, id); after.Arch != "" || after.Published != nil {
			t.Errorf("row after the lost hand-back: arch %q published %v; want neither written", after.Arch, after.Published)
		}
	})
}

// TestResumeWithoutOutbox checks that a manager with no outbox resumes as
// before and still clears the pending mark.
func TestResumeWithoutOutbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newResumeFixture(t, e)
		if f.m.outbox != nil {
			t.Fatal("the fixture has an outbox")
		}
		for name, edit := range map[string]func(*sandboxRow){"suspended": nil, "running": seedRunning} {
			id := f.seed(t, tablesTestTenant, edit)
			if err := f.m.Resume(f.ctx, id); err != nil {
				t.Fatalf("Resume of the %s sandbox failed: %v", name, err)
			}
			if after := f.stored(t, id); after.ResumePending || after.State != rowStateRunning {
				t.Errorf("%s sandbox after Resume: pending %v state %q; want cleared and running", name, after.ResumePending, after.State)
			}
		}
	})
}
