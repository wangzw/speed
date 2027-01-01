package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// createFixture is a manager over a real database with a fake leaser, fake
// slots, a fake destroyer and a fake runtime.
type createFixture struct {
	m         *manager
	database  sandboxDatabase
	runtime   *fakeRuntime
	tunables  *fakeTunables
	leaser    *fakeLeaser
	slots     *fakeSlots
	destroyer *fakeDestroyer
	calls     *fakeCallsServer
	outbox    *fakeTxOutbox
	reader    *metric.ManualReader
	ctx       context.Context
}

func newCreateFixture(t *testing.T, e engine) *createFixture {
	t.Helper()
	database := openSandboxDatabase(t, e)
	reader, meter := readerFor(t)
	runtime := &fakeRuntime{}
	runtime.setCapabilities(sandbox.Capabilities{Isolation: true, DiskLimit: true})
	tunables := newFakeTunables()
	m, err := newManager(deps{
		DB:       database.DB(),
		Dialect:  database.Dialect(),
		Runtime:  runtime,
		Tunables: tunables,
		Config:   declarationTestConfig(t, false, "*"),
		Meter:    meter,
		Catalog:  database.roster,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	f := &createFixture{
		m:         m,
		database:  database,
		runtime:   runtime,
		tunables:  tunables,
		leaser:    &fakeLeaser{db: m.db, lock: m.stmts.Lock != ""},
		slots:     &fakeSlots{},
		destroyer: &fakeDestroyer{},
		calls:     &fakeCallsServer{},
		reader:    reader,
		ctx:       database.enter(t, string(tablesTestTenant)),
	}
	m.leases = f.leaser
	m.slots = f.slots
	m.destroyer = f.destroyer
	m.calls = f.calls
	return f
}

func createDeclaration() sandbox.Declaration {
	return sandbox.Declaration{
		Image:  "alpine:3.20",
		User:   sandbox.User{UID: 1000, GID: 1000},
		Mounts: []sandbox.Mount{{Source: "work", Target: "/work"}},
		Env:    map[string]string{"TOKEN": "create-secret"},
		Ports:  []sandbox.Port{{Port: 8080}},
		Labels: map[string]string{"job": "7"},
	}
}

func (f *createFixture) stored(t *testing.T, id string) sandboxRow {
	t.Helper()
	var row sandboxRow
	if err := f.database.session(t).Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatalf("reading sandbox %s: %v", id, err)
	}
	return row
}

func (f *createFixture) count(t *testing.T, model any) int64 {
	t.Helper()
	var n int64
	if err := f.database.session(t).Model(model).Count(&n).Error; err != nil {
		t.Fatalf("counting rows: %v", err)
	}
	return n
}

func (f *createFixture) wantNoRow(t *testing.T) {
	t.Helper()
	if n := f.count(t, &sandboxRow{}); n != 0 {
		t.Errorf("the database holds %d sandbox rows, want none", n)
	}
}

func (f *createFixture) wantEnsureCalls(t *testing.T, want int) {
	t.Helper()
	if n := len(f.runtime.ensureCalls.all()); n != want {
		t.Errorf("Ensure was called %d times, want %d", n, want)
	}
}

func (f *createFixture) wantInsertCalls(t *testing.T, want int) {
	t.Helper()
	if n := len(f.leaser.insertCalls.all()); n != want {
		t.Errorf("insertHeld was called %d times, want %d", n, want)
	}
}

func (f *createFixture) operations(t *testing.T, outcome string) int64 {
	t.Helper()
	sum, ok := collected(t, f.reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("sandbox.operations is not an int64 sum")
	}
	for _, p := range sum.DataPoints {
		op, _ := p.Attributes.Value("operation")
		out, _ := p.Attributes.Value("outcome")
		if op.AsString() == "Create" && out.AsString() == outcome {
			return p.Value
		}
	}
	return 0
}

// suspendRow makes a stored sandbox look suspended, with the lease free.
func (f *createFixture) suspendRow(t *testing.T, id string) {
	t.Helper()
	err := f.database.session(t).Model(&sandboxRow{}).Where("id = ?", id).Updates(map[string]any{
		"state": rowStateSuspended, "suspend_reason": string(sandbox.SuspendForced), "published": nil,
	}).Error
	if err != nil {
		t.Fatalf("suspending sandbox %s: %v", id, err)
	}
}

// TestPreparationReachesEnsureWhileHonoured checks that the preparation items
// are stored, read back, handed to Ensure on create and on resume, and that a
// resume after the backend stopped honouring them is refused with the row left
// suspended.
func TestPreparationReachesEnsureWhileHonoured(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		f.runtime.setCapabilities(sandbox.Capabilities{Preparation: true})
		d := createDeclaration()
		d.Mounts = append(d.Mounts, sandbox.Mount{Source: "tools", Target: "/opt/tools", ReadOnly: true})
		d.Preparation = sandbox.Preparation{
			Passwd: &sandbox.PasswdEntry{Name: "agent", Home: sandbox.ScratchDir, Shell: "/bin/sh"},
			Links:  []sandbox.Link{{Name: "git", Target: "/opt/tools/bin/git"}},
		}
		created, err := f.m.Create(f.ctx, d)
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		got, err := f.m.Get(f.ctx, created.ID)
		if err != nil || !reflect.DeepEqual(got.Preparation, d.Preparation) {
			t.Errorf("Get = %+v, %v, want the declared preparation %+v", got.Preparation, err, d.Preparation)
		}

		f.suspendRow(t, created.ID)
		f.runtime.setCapabilities(sandbox.Capabilities{})
		if err = f.m.Resume(f.ctx, created.ID); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Fatalf("Resume error = %v, want it to wrap ErrInvalidRequest", err)
		}
		if state := f.stored(t, created.ID).State; state != rowStateSuspended {
			t.Errorf("state = %q after the refused resume, want suspended", state)
		}
		f.wantEnsureCalls(t, 1)

		f.runtime.setCapabilities(sandbox.Capabilities{Preparation: true})
		if err = f.m.Resume(f.ctx, created.ID); err != nil {
			t.Fatalf("Resume failed while preparation is honoured: %v", err)
		}
		for i, inst := range f.runtime.ensureCalls.all() {
			if !reflect.DeepEqual(inst.Preparation, d.Preparation) {
				t.Errorf("Ensure call %d got preparation %+v, want %+v", i, inst.Preparation, d.Preparation)
			}
		}
		f.wantEnsureCalls(t, 2)
	})
}

// TestCreateReturnsRunningSandbox checks that Create stores the sandbox and
// its labels, takes a slot, starts the instance with the lease's generation
// and environment, and returns it running with its addresses.
func TestCreateReturnsRunningSandbox(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		want := []sandbox.PublishedPort{{Port: 8080, Protocol: sandbox.TCP, Host: "10.0.0.1", HostPort: 40000}}
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Ports: want}, nil
		}

		got, err := f.m.Create(f.ctx, createDeclaration())
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if got.State != sandbox.StateRunning || got.ID == "" {
			t.Fatalf("Create returned state %q, ID %q; want a running sandbox with an ID", got.State, got.ID)
		}
		if !slices.Equal(got.Published, want) {
			t.Errorf("Published = %v, want %v", got.Published, want)
		}
		if got.Ports[0].Protocol != sandbox.TCP {
			t.Errorf("the empty port protocol was returned as %q, want tcp", got.Ports[0].Protocol)
		}

		row := f.stored(t, got.ID)
		if row.State != rowStateRunning || row.Published == nil {
			t.Errorf("stored state %q, published %v; want running with addresses", row.State, row.Published)
		}
		var labels []labelRow
		if err = f.database.session(t).Where("sandbox_id = ?", got.ID).Find(&labels).Error; err != nil {
			t.Fatalf("reading labels: %v", err)
		}
		if len(labels) != 1 || labels[0].Key != "job" || labels[0].Value != "7" {
			t.Errorf("stored labels = %v, want job=7", labels)
		}
		if occ := f.slots.occupyCalls.all(); len(occ) != 1 || occ[0].TenantID != string(tablesTestTenant) {
			t.Errorf("occupy calls = %v, want one for %s", occ, tablesTestTenant)
		}
		calls := f.runtime.ensureCalls.all()
		if len(calls) != 1 {
			t.Fatalf("Ensure was called %d times, want 1", len(calls))
		}
		held := f.leaser.leases()
		if len(held) != 1 || calls[0].Generation != held[0].Generation() {
			t.Errorf("Ensure got generation %d, want the lease's generation", calls[0].Generation)
		}
		if calls[0].Env["TOKEN"] != "create-secret" {
			t.Errorf("Ensure got env %v, want the declared environment", calls[0].Env)
		}

		second, err := f.m.Create(f.ctx, createDeclaration())
		if err != nil {
			t.Fatalf("second Create failed: %v", err)
		}
		if second.ID == got.ID {
			t.Errorf("two creates without a key returned the same sandbox %s", got.ID)
		}
		if n := f.count(t, &sandboxRow{}); n != 2 {
			t.Errorf("the database holds %d sandboxes, want 2", n)
		}
		if n := f.operations(t, "ok"); n != 2 {
			t.Errorf("sandbox.operations counted %d successful Create calls, want 2", n)
		}
		hist, ok := collected(t, f.reader, "sandbox.runtime.duration").Data.(metricdata.Histogram[float64])
		if !ok {
			t.Fatal("sandbox.runtime.duration is not a float64 histogram")
		}
		var ensures uint64
		for _, p := range hist.DataPoints {
			if op, _ := p.Attributes.Value("operation"); op.AsString() == "ensure" {
				ensures += p.Count
			}
		}
		if ensures != 2 {
			t.Errorf("sandbox.runtime.duration recorded %d ensure calls, want 2", ensures)
		}
	})
}

// TestCreateRejectsWithoutRow checks that Create refuses an invalid
// declaration, unusable mount or port, root user, unsupported isolation or
// preparation, or disallowed image before it writes a row or starts an
// instance.
func TestCreateRejectsWithoutRow(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(d *sandbox.Declaration)
		want   error
	}{
		{"missing image", func(d *sandbox.Declaration) { d.Image = "" }, sandbox.ErrInvalidRequest},
		{"root user", func(d *sandbox.Declaration) { d.User.UID = 0 }, sandbox.ErrInvalidRequest},
		{"duplicate mount target", func(d *sandbox.Declaration) {
			d.Mounts = append(d.Mounts, sandbox.Mount{Source: "other", Target: "/work/"})
		}, sandbox.ErrInvalidRequest},
		{"absolute sub path", func(d *sandbox.Declaration) { d.Mounts[0].SubPath = "/etc" }, sandbox.ErrInvalidRequest},
		{"sub path escaping the source", func(d *sandbox.Declaration) { d.Mounts[0].SubPath = "../x" }, sandbox.ErrMountNotAllowed},
		{"port zero", func(d *sandbox.Declaration) { d.Ports = []sandbox.Port{{Port: 0}} }, sandbox.ErrInvalidRequest},
		{"negative limit", func(d *sandbox.Declaration) { d.Limits.PIDs = -1 }, sandbox.ErrInvalidRequest},
		{"isolation not honoured", func(d *sandbox.Declaration) { d.Isolated = true }, sandbox.ErrInvalidRequest},
		{"preparation not honoured", func(d *sandbox.Declaration) {
			d.Preparation.Passwd = &sandbox.PasswdEntry{Name: "agent", Home: "/", Shell: "/bin/sh"}
		}, sandbox.ErrInvalidRequest},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				f.runtime.setCapabilities(sandbox.Capabilities{})
				d := createDeclaration()
				tc.mutate(&d)
				_, err := f.m.Create(f.ctx, d)
				if !errors.Is(err, tc.want) {
					t.Fatalf("Create error = %v, want %v", err, tc.want)
				}
				f.wantNoRow(t)
				f.wantInsertCalls(t, 0)
				f.wantEnsureCalls(t, 0)
				if n := f.operations(t, outcomeOf(err)); n != 1 {
					t.Errorf("sandbox.operations counted %d rejected Create calls, want 1", n)
				}
			})
		}
		t.Run("image not on the list", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.m.cfg = declarationTestConfig(t, false, "docker.io/library/debian:*")
			_, err := f.m.Create(f.ctx, createDeclaration())
			if !errors.Is(err, sandbox.ErrImageNotAllowed) {
				t.Fatalf("Create error = %v, want ErrImageNotAllowed", err)
			}
			f.wantNoRow(t)
			f.wantInsertCalls(t, 0)
			f.wantEnsureCalls(t, 0)
		})
	})
}

// TestMountTargetNotScratchDir checks that Create refuses a mount whose target
// is the scratch directory, lies inside it or spells it through dot dot,
// naming the directory and writing no row, and accepts targets that only share
// its prefix.
func TestMountTargetNotScratchDir(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, target := range []string{
			sandbox.ScratchDir, sandbox.ScratchDir + "/", sandbox.ScratchDir + "/x/y", "/a/../.speed-scratch/x",
		} {
			t.Run("rejects "+target, func(t *testing.T) {
				f := newCreateFixture(t, e)
				d := createDeclaration()
				d.Mounts = []sandbox.Mount{{Source: "scratch", Target: target}}
				_, err := f.m.Create(f.ctx, d)
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Fatalf("Create error = %v, want ErrInvalidRequest", err)
				}
				if !strings.Contains(err.Error(), sandbox.ScratchDir) {
					t.Errorf("Create error = %q, want it to name %s", err, sandbox.ScratchDir)
				}
				f.wantNoRow(t)
				f.wantInsertCalls(t, 0)
				f.wantEnsureCalls(t, 0)
			})
		}
		for _, target := range []string{"/.speed-scratch-2", "/.speed-scratch.d"} {
			t.Run("accepts "+target, func(t *testing.T) {
				f := newCreateFixture(t, e)
				d := createDeclaration()
				d.Mounts = []sandbox.Mount{{Source: "scratch", Target: target}}
				if _, err := f.m.Create(f.ctx, d); err != nil {
					t.Fatalf("Create failed: %v", err)
				}
				if n := f.count(t, &sandboxRow{}); n != 1 {
					t.Errorf("the database holds %d sandboxes, want 1", n)
				}
			})
		}
	})
}

// TestCreateStoresCalls checks that Create writes the declared Calls to the
// row once and hands it back through Create, Get and List, and that a
// declaration without Calls stores false.
func TestCreateStoresCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, calls := range []bool{true, false} {
			t.Run(fmt.Sprintf("calls %v", calls), func(t *testing.T) {
				f := newCreateFixture(t, e)
				d := createDeclaration()
				d.Calls = calls
				created, err := f.m.Create(f.ctx, d)
				if err != nil {
					t.Fatalf("Create failed: %v", err)
				}
				if created.Calls != calls {
					t.Errorf("Create returned Calls = %v, want %v", created.Calls, calls)
				}
				if row := f.stored(t, created.ID); row.Calls != calls {
					t.Errorf("the calls column = %v, want %v", row.Calls, calls)
				}
				got, err := f.m.Get(f.ctx, created.ID)
				if err != nil || got.Calls != calls {
					t.Errorf("Get returned Calls = %v, %v, want %v", got.Calls, err, calls)
				}
				list, err := f.m.List(f.ctx, sandbox.ListQuery{})
				if err != nil || len(list) != 1 || list[0].Calls != calls {
					t.Errorf("List returned %+v, %v, want one sandbox with Calls = %v", list, err, calls)
				}
			})
		}
	})
}

// TestCreateResolvesLimits checks that Create fills unset limits from the
// tunable defaults, keeps declared ones, fails when the defaults are
// unreadable, and records a disk limit only where the backend supports it.
func TestCreateResolvesLimits(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("zero items take the defaults", func(t *testing.T) {
			f := newCreateFixture(t, e)
			d := createDeclaration()
			d.Limits = sandbox.Limits{CPUMillis: 250, DiskBytes: 5 << 30}
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			defaults := f.tunables.DefaultLimits
			want := sandbox.Limits{CPUMillis: 250, MemoryBytes: defaults.MemoryBytes, PIDs: defaults.PIDs, DiskBytes: 5 << 30}
			if got.Limits != want {
				t.Errorf("Limits = %+v, want %+v", got.Limits, want)
			}
			declared, err := decodeColumnValue[sandbox.Limits]("id", "declared_limits", f.stored(t, got.ID).DeclaredLimits)
			if err != nil || declared != d.Limits {
				t.Errorf("declared_limits = %+v (%v), want %+v", declared, err, d.Limits)
			}
		})
		t.Run("all given reads no default", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.tunables.DefaultLimitsErr = errors.New("settings down")
			d := createDeclaration()
			d.Limits = sandbox.Limits{CPUMillis: 1, MemoryBytes: 2, PIDs: 3}
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.Limits != d.Limits {
				t.Errorf("Limits = %+v, want %+v", got.Limits, d.Limits)
			}
		})
		t.Run("unreadable default", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.tunables.DefaultLimitsErr = errors.New("settings down")
			_, err := f.m.Create(f.ctx, createDeclaration())
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("Create error = %v, want ErrRuntimeUnavailable", err)
			}
			f.wantNoRow(t)
			f.wantInsertCalls(t, 0)
		})
		t.Run("disk limit without backend support", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.runtime.setCapabilities(sandbox.Capabilities{})
			d := createDeclaration()
			d.Limits.DiskBytes = 5 << 30
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.Limits.DiskBytes != 0 {
				t.Errorf("DiskBytes = %d, want 0", got.Limits.DiskBytes)
			}
		})
		t.Run("disk limit with backend support", func(t *testing.T) {
			f := newCreateFixture(t, e)
			d := createDeclaration()
			d.Limits.DiskBytes = 5 << 30
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.Limits.DiskBytes != 5<<30 {
				t.Errorf("DiskBytes = %d, want %d", got.Limits.DiskBytes, int64(5<<30))
			}
		})
	})
}

// TestCreateSlotRefusalsLeaveNoRow checks that a quota or capacity refusal
// from the slot counter fails Create without leaving a sandbox or label row.
func TestCreateSlotRefusalsLeaveNoRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, refusal := range []error{sandbox.ErrQuotaExceeded, sandbox.ErrCapacityExceeded} {
			t.Run(refusal.Error(), func(t *testing.T) {
				f := newCreateFixture(t, e)
				f.slots.occupyFn = func(context.Context, *gorm.DB, string) error { return refusal }
				_, err := f.m.Create(f.ctx, createDeclaration())
				if !errors.Is(err, refusal) {
					t.Fatalf("Create error = %v, want %v", err, refusal)
				}
				f.wantNoRow(t)
				if n := f.count(t, &labelRow{}); n != 0 {
					t.Errorf("the database holds %d label rows, want none", n)
				}
				f.wantEnsureCalls(t, 0)
			})
		}
	})
}

// createExisting creates a sandbox with the key and then makes the leaser
// report the key as taken on every later insert.
func createExisting(t *testing.T, f *createFixture, key string) sandbox.Sandbox {
	t.Helper()
	d := createDeclaration()
	d.IdempotencyKey = key
	got, err := f.m.Create(f.ctx, d)
	if err != nil {
		t.Fatalf("creating the first sandbox: %v", err)
	}
	f.leaser.insertErr = errIdempotencyTaken
	return got
}

// TestCreateSameKeySameDeclaration checks that Create with an idempotency
// key already used by the same declaration returns the existing sandbox,
// resuming it first when it is suspended.
func TestCreateSameKeySameDeclaration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("running", func(t *testing.T) {
			f := newCreateFixture(t, e)
			first := createExisting(t, f, "k1")
			d := createDeclaration()
			d.IdempotencyKey = "k1"
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.ID != first.ID || got.State != sandbox.StateRunning {
				t.Errorf("Create returned %s in state %q, want %s running", got.ID, got.State, first.ID)
			}
			if n := f.count(t, &sandboxRow{}); n != 1 {
				t.Errorf("the database holds %d sandboxes, want 1", n)
			}
		})
		t.Run("suspended", func(t *testing.T) {
			f := newCreateFixture(t, e)
			first := createExisting(t, f, "k1")
			f.suspendRow(t, first.ID)
			d := createDeclaration()
			d.IdempotencyKey = "k1"
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.ID != first.ID || got.State != sandbox.StateRunning {
				t.Errorf("Create returned %s in state %q, want %s running", got.ID, got.State, first.ID)
			}
			if row := f.stored(t, first.ID); row.State != rowStateRunning {
				t.Errorf("stored state = %q, want running", row.State)
			}
			if n := f.operations(t, "ok"); n != 2 {
				t.Errorf("sandbox.operations counted %d successful Create calls, want 2", n)
			}
		})
	})
}

// TestCreateSameKeyDifferentDeclaration checks that Create with an
// idempotency key already used by a different declaration fails with an
// idempotency conflict and leaves the stored sandbox as it was.
func TestCreateSameKeyDifferentDeclaration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		first := createExisting(t, f, "k1")
		before := f.stored(t, first.ID)
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		d.Image = "busybox:1"
		_, err := f.m.Create(f.ctx, d)
		if !errors.Is(err, sandbox.ErrIdempotencyConflict) {
			t.Fatalf("Create error = %v, want ErrIdempotencyConflict", err)
		}
		after := f.stored(t, first.ID)
		if after.Image != before.Image || after.State != before.State {
			t.Errorf("the stored sandbox changed: image %q state %q", after.Image, after.State)
		}
		f.wantEnsureCalls(t, 1)
	})
}

// TestIdempotentCreateComparesCalls checks that a repeated Create under the
// same key hits the stored sandbox when Calls matches and answers an
// idempotency conflict when only Calls differs, in either direction.
func TestIdempotentCreateComparesCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, stored := range []bool{true, false} {
			t.Run(fmt.Sprintf("stored calls %v", stored), func(t *testing.T) {
				f := newCreateFixture(t, e)
				first := createDeclaration()
				first.IdempotencyKey = "k1"
				first.Calls = stored
				created, err := f.m.Create(f.ctx, first)
				if err != nil {
					t.Fatalf("creating the first sandbox: %v", err)
				}
				f.leaser.insertErr = errIdempotencyTaken

				same, err := f.m.Create(f.ctx, first)
				if err != nil || same.ID != created.ID || same.Calls != stored {
					t.Fatalf("Create with the same Calls = %s, Calls %v, %v; want %s with Calls %v",
						same.ID, same.Calls, err, created.ID, stored)
				}
				other := first
				other.Calls = !stored
				if _, err = f.m.Create(f.ctx, other); !errors.Is(err, sandbox.ErrIdempotencyConflict) {
					t.Fatalf("Create with Calls = %v error = %v, want ErrIdempotencyConflict", !stored, err)
				}
				if n := f.count(t, &sandboxRow{}); n != 1 {
					t.Errorf("the database holds %d sandboxes, want 1", n)
				}
			})
		}
	})
}

// TestCreateSameKeyIgnoresEnv checks that a repeated Create does not compare
// the environment and does not change the stored one.
func TestCreateSameKeyIgnoresEnv(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		first := createExisting(t, f, "k1")
		before := f.stored(t, first.ID)
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		d.Env = map[string]string{"OTHER": "value"}
		got, err := f.m.Create(f.ctx, d)
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if got.ID != first.ID {
			t.Errorf("Create returned %s, want %s", got.ID, first.ID)
		}
		if after := f.stored(t, first.ID); after.Env != before.Env {
			t.Error("the env column changed")
		}
	})
}

// TestCreateSameKeyBusy checks that Create with an existing key whose
// sandbox cannot be resumed because it is busy returns the busy error
// together with the sandbox as stored.
func TestCreateSameKeyBusy(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		first := createExisting(t, f, "k1")
		f.suspendRow(t, first.ID)
		f.leaser.acquireFn = func(context.Context, sandboxRef, leaseMode, string,
			func(*gorm.DB, *sandboxRow) error,
		) (heldLease, error) {
			return nil, sandbox.ErrSandboxBusy
		}
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		got, err := f.m.Create(f.ctx, d)
		if !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Fatalf("Create error = %v, want ErrSandboxBusy", err)
		}
		if got.ID != first.ID || got.State != sandbox.StateSuspended {
			t.Errorf("Create returned %q in state %q, want the suspended %s", got.ID, got.State, first.ID)
		}
	})
}

// TestCreateSameKeyVanishedRetriesOnce checks that Create retries the insert
// once when the sandbox holding the key has disappeared, and answers busy
// when the key is taken again.
func TestCreateSameKeyVanishedRetriesOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("second insert succeeds", func(t *testing.T) {
			f := newCreateFixture(t, e)
			var inserts atomic.Int32
			inner := &fakeLeaser{db: f.m.db, lock: f.m.stmts.Lock != ""}
			f.leaser.insertHeldFn = func(ctx context.Context, row *sandboxRow, labels []labelRow, op string,
				inTx func(tx *gorm.DB) error,
			) (heldLease, error) {
				if inserts.Add(1) == 1 {
					return nil, errIdempotencyTaken
				}
				return inner.insertHeld(ctx, row, labels, op, inTx)
			}
			d := createDeclaration()
			d.IdempotencyKey = "gone"
			got, err := f.m.Create(f.ctx, d)
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.State != sandbox.StateRunning || inserts.Load() != 2 {
				t.Errorf("state %q after %d inserts, want running after 2", got.State, inserts.Load())
			}
		})
		t.Run("second insert meets the key again", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.leaser.insertErr = errIdempotencyTaken
			d := createDeclaration()
			d.IdempotencyKey = "gone"
			_, err := f.m.Create(f.ctx, d)
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Create error = %v, want ErrSandboxBusy", err)
			}
			f.wantInsertCalls(t, 2)
			f.wantEnsureCalls(t, 0)
		})
	})
}

// buryOnAcquire makes every acquire first turn the row it names into a
// tombstone, the way a Destroy between reading the key holder and resuming it
// does, and then acquire as usual. after runs once each row is buried.
func buryOnAcquire(t *testing.T, f *createFixture, after func(buried sandboxRow)) {
	t.Helper()
	inner := &fakeLeaser{db: f.m.db, lock: f.m.stmts.Lock != ""}
	f.leaser.acquireFn = func(ctx context.Context, ref sandboxRef, mode leaseMode, op string,
		inTx func(*gorm.DB, *sandboxRow) error,
	) (heldLease, error) {
		err := f.database.session(t).Model(&sandboxRow{}).Where("id = ?", ref.ID).
			Update("state", rowStateDestroyed).Error
		if err != nil {
			t.Fatalf("burying sandbox %s: %v", ref.ID, err)
		}
		after(f.stored(t, ref.ID))
		return inner.acquire(ctx, ref, mode, op, inTx)
	}
}

// TestCreateSameKeyDestroyedBeforeResume checks that Create creates a new
// sandbox when the sandbox holding the key was destroyed before it could be
// resumed.
func TestCreateSameKeyDestroyedBeforeResume(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		first := createExisting(t, f, "k1")
		inserted := len(f.leaser.insertCalls.all())
		buryOnAcquire(t, f, func(sandboxRow) { f.leaser.insertErr = nil })
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		got, err := f.m.Create(f.ctx, d)
		if errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Fatalf("Create error = %v, matches ErrSandboxNotFound", err)
		}
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if got.ID == "" || got.ID == first.ID || got.State != sandbox.StateRunning {
			t.Errorf("Create returned %q in state %q, want a new running sandbox other than %s",
				got.ID, got.State, first.ID)
		}
		if n := len(f.leaser.insertCalls.all()) - inserted; n != 2 {
			t.Errorf("insertHeld was called %d times, want 2", n)
		}
	})
}

// TestCreateSameKeyDestroyedBeforeResumeTwice checks that Create answers
// busy, not sandbox not found, when the key is taken again by a sandbox that
// is destroyed before the resume as well.
func TestCreateSameKeyDestroyedBeforeResumeTwice(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		createExisting(t, f, "k1")
		inserted := len(f.leaser.insertCalls.all())
		racers := 0
		buryOnAcquire(t, f, func(buried sandboxRow) {
			if racers > 0 {
				return
			}
			racers++
			racer := buried
			racer.ID = "racer"
			racer.State = rowStateRunning
			db := f.database.session(t)
			if err := db.Create(&racer).Error; err != nil {
				t.Fatalf("inserting the racing sandbox: %v", err)
			}
			labels := newLabelRows(racer.TenantID, racer.ID, createDeclaration().Labels)
			if err := db.Create(&labels).Error; err != nil {
				t.Fatalf("inserting the racing labels: %v", err)
			}
		})
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		got, err := f.m.Create(f.ctx, d)
		if !errors.Is(err, sandbox.ErrSandboxBusy) || errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Fatalf("Create error = %v, want ErrSandboxBusy without ErrSandboxNotFound", err)
		}
		if !reflect.DeepEqual(got, sandbox.Sandbox{}) {
			t.Errorf("Create returned %+v, want the zero Sandbox", got)
		}
		if n := len(f.leaser.insertCalls.all()) - inserted; n != 2 {
			t.Errorf("insertHeld was called %d times, want 2", n)
		}
	})
}

// TestCreateSameKeyDestroyedAfterResume buries the key holder right after the
// resume hands its lease back, so the resume succeeds and the read that
// follows finds a tombstone.
func TestCreateSameKeyDestroyedAfterResume(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		first := createExisting(t, f, "k1")
		inserted := len(f.leaser.insertCalls.all())
		releases := 0
		f.leaser.releaseFn = func(ctx context.Context, h *fakeHeldLease, inTx func(*gorm.DB, *sandboxRow) error) error {
			releases++
			err := h.release(ctx, inTx)
			if releases > 1 {
				return err
			}
			buried := f.database.session(t).Model(&sandboxRow{}).Where("id = ?", h.row.ID).
				Update("state", rowStateDestroyed).Error
			if buried != nil {
				t.Fatalf("burying sandbox %s: %v", h.row.ID, buried)
			}
			f.leaser.insertErr = nil
			return err
		}
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		got, err := f.m.Create(f.ctx, d)
		if errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Fatalf("Create error = %v, matches ErrSandboxNotFound", err)
		}
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if got.ID == "" || got.ID == first.ID || got.State != sandbox.StateRunning {
			t.Errorf("Create returned %q in state %q, want a new running sandbox other than %s",
				got.ID, got.State, first.ID)
		}
		if n := len(f.leaser.insertCalls.all()) - inserted; n != 2 {
			t.Errorf("insertHeld was called %d times, want 2", n)
		}
	})
}

// TestCreateSameKeyBusyAfterDestroyed checks that Create answers busy, not
// sandbox not found, when the lease cannot be taken because the key holder
// is busy and has been destroyed since.
func TestCreateSameKeyBusyAfterDestroyed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		createExisting(t, f, "k1")
		f.leaser.acquireFn = func(_ context.Context, ref sandboxRef, _ leaseMode, _ string,
			_ func(*gorm.DB, *sandboxRow) error,
		) (heldLease, error) {
			err := f.database.session(t).Model(&sandboxRow{}).Where("id = ?", ref.ID).
				Update("state", rowStateDestroyed).Error
			if err != nil {
				t.Fatalf("burying sandbox %s: %v", ref.ID, err)
			}
			return nil, fmt.Errorf("sandbox %s: %w", ref.ID, sandbox.ErrSandboxBusy)
		}
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		got, err := f.m.Create(f.ctx, d)
		if !errors.Is(err, sandbox.ErrSandboxBusy) || errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Fatalf("Create error = %v, want ErrSandboxBusy without ErrSandboxNotFound", err)
		}
		if !reflect.DeepEqual(got, sandbox.Sandbox{}) {
			t.Errorf("Create returned %+v, want the zero Sandbox", got)
		}
	})
}

// TestMountRefusalFromRuntimeCarriesType checks that a mount refusal the
// backend returns without a *sandbox.MountNotAllowedError reaches the caller of
// Create and Resume inside one with empty fields and the backend's text, and
// that one the backend typed reaches it as it is.
func TestMountRefusalFromRuntimeCarriesType(t *testing.T) {
	typed := &sandbox.MountNotAllowedError{
		Source: "repo", SubPath: "a", Target: "/work",
		Err: fmt.Errorf("%w: mount target %q", sandbox.ErrMountNotAllowed, "/work"),
	}
	cases := []struct {
		name string
		fail error
		// want is the value the caller must find, nil for a new one with empty fields.
		want *sandbox.MountNotAllowedError
	}{
		{"untyped", fmt.Errorf("%w: the daemon refused", sandbox.ErrMountNotAllowed), nil},
		{"typed", typed, typed},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range cases {
			check := func(t *testing.T, err error) {
				t.Helper()
				got, ok := errors.AsType[*sandbox.MountNotAllowedError](err)
				switch {
				case !ok:
					t.Fatalf("error = %v, want a *MountNotAllowedError", err)
				case tc.want != nil && got != tc.want:
					t.Errorf("error carries %+v, want the backend's %+v", got, tc.want)
				case tc.want == nil && (got.Source != "" || got.SubPath != "" || got.Target != ""):
					t.Errorf("error carries %+v, want empty fields", got)
				}
				if err.Error() != tc.fail.Error() {
					t.Errorf("error text %q, want the backend's %q", err.Error(), tc.fail.Error())
				}
			}
			ensureFn := func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
				return sandbox.EnsureResult{}, tc.fail
			}
			t.Run("create "+tc.name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				f.runtime.ensureFn = ensureFn
				_, err := f.m.Create(f.ctx, createDeclaration())
				check(t, err)
			})
			t.Run("resume "+tc.name, func(t *testing.T) {
				f := newResumeFixture(t, e)
				id := f.seed(t, tablesTestTenant, nil)
				f.runtime.ensureFn = ensureFn
				check(t, f.m.Resume(f.ctx, id))
			})
		}
	})
}

// TestCreateUndoesOnEnsureFailure checks that Create turns a failed instance
// start into a tombstone, frees the slot, destroys what was started and
// returns the matching error and no sandbox, even when that destroy fails.
func TestCreateUndoesOnEnsureFailure(t *testing.T) {
	cases := []struct {
		name string
		fail error
		want error
	}{
		{"plain error", errors.New("daemon down"), sandbox.ErrRuntimeUnavailable},
		{"mount refused", sandbox.ErrMountNotAllowed, sandbox.ErrMountNotAllowed},
		{"image unusable", sandbox.ErrImageUnusable, sandbox.ErrImageUnusable},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					return sandbox.EnsureResult{}, tc.fail
				}
				got, err := f.m.Create(f.ctx, createDeclaration())
				if !errors.Is(err, tc.want) {
					t.Fatalf("Create error = %v, want %v", err, tc.want)
				}
				if got.ID != "" {
					t.Errorf("Create returned sandbox %s with the error, want none", got.ID)
				}
				f.wantEnsureCalls(t, 1)
				rows := f.database.session(t)
				var row sandboxRow
				if err = rows.Take(&row).Error; err != nil {
					t.Fatalf("reading the tombstone: %v", err)
				}
				if row.State != rowStateDestroyed || row.Published != nil {
					t.Errorf("stored state %q, published %v; want a tombstone without addresses", row.State, row.Published)
				}
				if n := len(f.slots.vacateCalls.all()); n != 1 {
					t.Errorf("vacate was called %d times, want 1", n)
				}
				destroyed := f.destroyer.destroyCalls.all()
				if len(destroyed) != 1 || destroyed[0].ID != row.ID || destroyed[0].TenantID != string(tablesTestTenant) {
					t.Errorf("destroy calls = %v, want one for %s", destroyed, row.ID)
				}
				if _, err = f.m.Get(f.ctx, row.ID); !errors.Is(err, sandbox.ErrSandboxNotFound) {
					t.Errorf("Get error = %v, want ErrSandboxNotFound", err)
				}
				listed, err := f.m.List(f.ctx, sandbox.ListQuery{})
				if err != nil || len(listed) != 0 {
					t.Errorf("List = %v, %v; want empty", listed, err)
				}
			})
		}
		t.Run("destroy failure keeps the result", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
				return sandbox.EnsureResult{}, errors.New("daemon down")
			}
			f.destroyer.destroyFn = func(context.Context, sandboxRef) error { return sandbox.ErrRuntimeUnavailable }
			_, err := f.m.Create(f.ctx, createDeclaration())
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("Create error = %v, want ErrRuntimeUnavailable", err)
			}
			if n := len(f.destroyer.destroyCalls.all()); n != 1 {
				t.Errorf("destroy was called %d times, want 1", n)
			}
		})
	})
}

// TestCreateReturnsSandboxWhenUndoFails checks that Create returns the
// running sandbox together with the start error and the busy error when the
// undo cannot release the lease, and does not destroy it.
func TestCreateReturnsSandboxWhenUndoFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		ensureErr := errors.New("daemon down")
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{}, ensureErr
		}
		f.leaser.releaseFn = func(context.Context, *fakeHeldLease,
			func(*gorm.DB, *sandboxRow) error,
		) error {
			return sandbox.ErrSandboxBusy
		}
		got, err := f.m.Create(f.ctx, createDeclaration())
		if !errors.Is(err, ensureErr) || !errors.Is(err, sandbox.ErrSandboxBusy) {
			t.Fatalf("Create error = %v, want one wrapping the Ensure error and ErrSandboxBusy", err)
		}
		if got.ID == "" || got.State != sandbox.StateRunning {
			t.Errorf("Create returned %q in state %q, want the running sandbox", got.ID, got.State)
		}
		if n := len(f.destroyer.destroyCalls.all()); n != 0 {
			t.Errorf("destroy was called %d times, want none", n)
		}
	})
}

// TestCreateCanceledContextUndoes checks that Create whose context is
// canceled during the instance start still buries the row and destroys the
// instance with a context that is not canceled.
func TestCreateCanceledContextUndoes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		f.runtime.ensureFn = func(c context.Context, _ sandbox.Instance) (sandbox.EnsureResult, error) {
			cancel()
			<-c.Done()
			return sandbox.EnsureResult{}, c.Err()
		}
		var destroyCtxErr error
		f.destroyer.destroyFn = func(c context.Context, _ sandboxRef) error {
			destroyCtxErr = c.Err()
			return nil
		}
		_, err := f.m.Create(ctx, createDeclaration())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Create error = %v, want context.Canceled", err)
		}
		var row sandboxRow
		if err = f.database.session(t).Take(&row).Error; err != nil {
			t.Fatalf("reading the row: %v", err)
		}
		if row.State != rowStateDestroyed {
			t.Errorf("stored state = %q, want a tombstone", row.State)
		}
		if n := len(f.destroyer.destroyCalls.all()); n != 1 {
			t.Fatalf("destroy was called %d times, want 1", n)
		}
		if destroyCtxErr != nil {
			t.Errorf("the destroy context was done: %v", destroyCtxErr)
		}
	})
}

// TestCreateKeyFreedByTombstone checks that Create with an idempotency key
// whose sandbox was destroyed creates a new sandbox.
func TestCreateKeyFreedByTombstone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		first := createExisting(t, f, "k1")
		f.leaser.insertErr = nil
		err := f.database.session(t).Model(&sandboxRow{}).Where("id = ?", first.ID).
			Update("state", rowStateDestroyed).Error
		if err != nil {
			t.Fatalf("burying the sandbox: %v", err)
		}
		d := createDeclaration()
		d.IdempotencyKey = "k1"
		d.Image = "busybox:1"
		got, err := f.m.Create(f.ctx, d)
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if got.ID == first.ID || got.State != sandbox.StateRunning {
			t.Errorf("Create returned %s in state %q, want a new running sandbox", got.ID, got.State)
		}
	})
}

// TestCreateReleasesWithCleanupContext checks that Create releases its lease
// with a context that survives the caller's cancellation and has a deadline,
// on success and on undo.
func TestCreateReleasesWithCleanupContext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, fail := range []bool{false, true} {
			name := "success"
			if fail {
				name = "undo"
			}
			t.Run(name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				ctx, cancel := context.WithCancel(f.ctx)
				defer cancel()
				f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					cancel()
					if fail {
						return sandbox.EnsureResult{}, errors.New("daemon down")
					}
					return sandbox.EnsureResult{}, nil
				}
				var seen struct {
					calls    int
					err      error
					deadline bool
				}
				f.leaser.releaseFn = func(c context.Context, h *fakeHeldLease, inTx func(*gorm.DB, *sandboxRow) error) error {
					seen.calls++
					seen.err = c.Err()
					_, seen.deadline = c.Deadline()
					return h.release(c, inTx)
				}
				_, _ = f.m.Create(ctx, createDeclaration())
				if seen.calls != 1 {
					t.Fatalf("Release was called %d times, want 1", seen.calls)
				}
				if seen.err != nil {
					t.Errorf("the Release context was done: %v", seen.err)
				}
				if !seen.deadline {
					t.Error("the Release context had no deadline, want exec-timeout")
				}
			})
		}
	})
}

// callsStartSnapshot is what a start hook saw of the manager's progress: how
// many Ensure calls and lease hand-backs had been made when start ran.
type callsStartSnapshot struct{ ensures, releases int }

// TestCreateStartsCallsAfterEnsure checks that Create calls start once, with
// the tenant and the new sandbox's identifier, after Ensure succeeded and the
// lease was handed back, and that a hand-back that fails calls it never.
func TestCreateStartsCallsAfterEnsure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("handed back", func(t *testing.T) {
			f := newCreateFixture(t, e)
			var seen []callsStartSnapshot
			f.calls.startFn = func(string, string) {
				seen = append(seen, callsStartSnapshot{
					ensures:  len(f.runtime.ensureCalls.all()),
					releases: len(f.leaser.releaseCalls.all()),
				})
			}
			got, err := f.m.Create(f.ctx, createDeclaration())
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			want := []fakeCallsStart{{TenantID: string(tablesTestTenant), SandboxID: got.ID}}
			if started := f.calls.startCalls.all(); !reflect.DeepEqual(started, want) {
				t.Errorf("start calls = %+v, want %+v", started, want)
			}
			if !reflect.DeepEqual(seen, []callsStartSnapshot{{ensures: 1, releases: 1}}) {
				t.Errorf("start ran after %+v, want one Ensure and one hand-back", seen)
			}
			if n := len(f.calls.stopCalls.all()); n != 0 {
				t.Errorf("stopAll was called %d times by Create, want none", n)
			}
		})
		t.Run("hand-back fails", func(t *testing.T) {
			f := newCreateFixture(t, e)
			f.leaser.releaseFn = func(context.Context, *fakeHeldLease, func(*gorm.DB, *sandboxRow) error) error {
				return sandbox.ErrSandboxBusy
			}
			if _, err := f.m.Create(f.ctx, createDeclaration()); !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Fatalf("Create error = %v, want ErrSandboxBusy", err)
			}
			f.wantEnsureCalls(t, 1)
			if started := f.calls.startCalls.all(); len(started) != 0 {
				t.Errorf("start calls = %+v after a failed hand-back, want none", started)
			}
		})
	})
}

// TestCreateUndoStartsNoCalls checks that a Create whose Ensure fails, and so
// is undone, never calls start.
func TestCreateUndoStartsNoCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, fail := range map[string]error{
			"plain error": errors.New("daemon down"),
			"sentinel":    sandbox.ErrImageUnusable,
		} {
			t.Run(name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					return sandbox.EnsureResult{}, fail
				}
				if _, err := f.m.Create(f.ctx, createDeclaration()); err == nil {
					t.Fatal("Create succeeded with a failing Ensure")
				}
				f.wantEnsureCalls(t, 1)
				if started := f.calls.startCalls.all(); len(started) != 0 {
					t.Errorf("start calls = %+v after an undone Create, want none", started)
				}
			})
		}
	})
}

// TestCreateHitStartsCalls checks that a Create that meets the sandbox of its
// idempotency key and resumes it calls start for that sandbox, whether it was
// running or suspended.
func TestCreateHitStartsCalls(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, suspended := range []bool{false, true} {
			name := "running"
			if suspended {
				name = "suspended"
			}
			t.Run(name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				first := createExisting(t, f, "k1")
				if suspended {
					f.suspendRow(t, first.ID)
				}
				before := len(f.calls.startCalls.all())

				d := createDeclaration()
				d.IdempotencyKey = "k1"
				got, err := f.m.Create(f.ctx, d)
				if err != nil {
					t.Fatalf("Create failed: %v", err)
				}
				if got.ID != first.ID {
					t.Fatalf("Create returned %s, want the existing %s", got.ID, first.ID)
				}
				started := f.calls.startCalls.all()
				want := fakeCallsStart{TenantID: string(tablesTestTenant), SandboxID: first.ID}
				if len(started) != before+1 || started[before] != want {
					t.Errorf("start calls = %+v, want one more for %+v after the first %d", started, want, before)
				}
			})
		}
	})
}

// assembleOutbox gives the fixture's manager a fake outbox.
func (f *createFixture) assembleOutbox(t *testing.T) *fakeTxOutbox {
	t.Helper()
	f.outbox = newFakeTxOutbox(t, f.m.db)
	f.m.outbox = f.outbox
	return f.outbox
}

// TestCreateHitStagesResumed checks that a Create that meets the sandbox of its
// idempotency key and resumes it stages one resumed event for that sandbox,
// whether it was running or suspended.
func TestCreateHitStagesResumed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, suspended := range []bool{false, true} {
			name := "running"
			if suspended {
				name = "suspended"
			}
			t.Run(name, func(t *testing.T) {
				f := newCreateFixture(t, e)
				fake := f.assembleOutbox(t)
				first := createExisting(t, f, "k1")
				wantResumedEvents(t, fake, string(tablesTestTenant))
				if suspended {
					f.suspendRow(t, first.ID)
				}

				d := createDeclaration()
				d.IdempotencyKey = "k1"
				got, err := f.m.Create(f.ctx, d)
				if err != nil {
					t.Fatalf("Create failed: %v", err)
				}
				if got.ID != first.ID {
					t.Fatalf("Create returned %s, want the existing %s", got.ID, first.ID)
				}
				wantResumedEvents(t, fake, string(tablesTestTenant), first.ID)
				if f.stored(t, first.ID).ResumePending {
					t.Error("the pending mark was not cleared")
				}
			})
		}
	})
}

// TestNewCreateNoResumedEvent checks that a Create that makes a new sandbox
// stages no event and never marks the row as resuming.
func TestNewCreateNoResumedEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		fake := f.assembleOutbox(t)
		var pending []bool
		f.runtime.ensureFn = func(_ context.Context, inst sandbox.Instance) (sandbox.EnsureResult, error) {
			pending = append(pending, f.stored(t, inst.SandboxID).ResumePending)
			return sandbox.EnsureResult{}, nil
		}

		got, err := f.m.Create(f.ctx, createDeclaration())
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if !reflect.DeepEqual(pending, []bool{false}) {
			t.Errorf("resume_pending during Ensure = %v, want one reading of false", pending)
		}
		wantResumedEvents(t, fake, string(tablesTestTenant))
		if f.stored(t, got.ID).ResumePending {
			t.Error("the new row is marked as resuming")
		}
	})
}

// TestArchWrittenOnFirstEnsure checks that the architecture the first
// successful Ensure reports is stored on the row and returned by Create and by
// Get.
func TestArchWrittenOnFirstEnsure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newCreateFixture(t, e)
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: "arm64"}, nil
		}

		got, err := f.m.Create(f.ctx, createDeclaration())
		if err != nil {
			t.Fatalf("Create failed: %v", err)
		}
		if got.Arch != "arm64" {
			t.Errorf("Create returned Arch %q, want arm64", got.Arch)
		}
		if row := f.stored(t, got.ID); row.Arch != "arm64" {
			t.Errorf("stored arch = %q, want arm64", row.Arch)
		}
		read, err := f.m.Get(f.ctx, got.ID)
		if err != nil {
			t.Fatalf("Get failed: %v", err)
		}
		if read.Arch != "arm64" {
			t.Errorf("Get returned Arch %q, want arm64", read.Arch)
		}
	})
}

// TestArchKeptOnLaterEnsure checks that a stored architecture is never
// overwritten by a later Ensure, that an Ensure that reports none writes
// nothing, and that the first one reported afterwards is stored.
func TestArchKeptOnLaterEnsure(t *testing.T) {
	ensuring := func(f *createFixture, arch string) {
		f.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			return sandbox.EnsureResult{Arch: arch}, nil
		}
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("later Ensure reports another", func(t *testing.T) {
			f := newCreateFixture(t, e)
			ensuring(f, "arm64")
			got, err := f.m.Create(f.ctx, createDeclaration())
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			ensuring(f, "amd64")
			if err = f.m.Resume(f.ctx, got.ID); err != nil {
				t.Fatalf("Resume of the running sandbox failed: %v", err)
			}
			f.suspendRow(t, got.ID)
			if err = f.m.Resume(f.ctx, got.ID); err != nil {
				t.Fatalf("Resume of the suspended sandbox failed: %v", err)
			}
			if row := f.stored(t, got.ID); row.Arch != "arm64" {
				t.Errorf("stored arch = %q, want arm64 kept", row.Arch)
			}
		})
		t.Run("empty report writes nothing", func(t *testing.T) {
			f := newCreateFixture(t, e)
			ensuring(f, "")
			got, err := f.m.Create(f.ctx, createDeclaration())
			if err != nil {
				t.Fatalf("Create failed: %v", err)
			}
			if got.Arch != "" || f.stored(t, got.ID).Arch != "" {
				t.Errorf("arch after an empty report: returned %q stored %q, want both empty", got.Arch, f.stored(t, got.ID).Arch)
			}
			ensuring(f, "amd64")
			if err = f.m.Resume(f.ctx, got.ID); err != nil {
				t.Fatalf("Resume failed: %v", err)
			}
			if row := f.stored(t, got.ID); row.Arch != "amd64" {
				t.Errorf("stored arch = %q, want amd64 written by the first non-empty report", row.Arch)
			}
		})
	})
}
