package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

const tablesTestTenant tenant.ID = "acme"

var tablesSentinels = []error{
	sandbox.ErrSandboxNotFound, sandbox.ErrCommandNotFound, sandbox.ErrStateConflict,
	sandbox.ErrCommandsRunning, sandbox.ErrSandboxBusy, sandbox.ErrIdempotencyConflict,
	sandbox.ErrQuotaExceeded, sandbox.ErrCapacityExceeded, sandbox.ErrImageNotAllowed,
	sandbox.ErrImageUnusable, sandbox.ErrMountNotAllowed, sandbox.ErrInvalidRequest,
	sandbox.ErrFileNotFound, sandbox.ErrSupervisorUnavailable, sandbox.ErrRuntimeUnavailable,
	sandbox.ErrInvalidConfig,
}

func tablesDeclaration() sandbox.Declaration {
	return sandbox.Declaration{
		IdempotencyKey: "key-1",
		Image:          "docker.io/library/alpine:3.20",
		User:           sandbox.User{UID: 1000, GID: 4294967295},
		Mounts: []sandbox.Mount{
			{Source: "work", SubPath: "a/b", Target: "/work", ReadOnly: true},
			{Source: "data", Target: "/data"},
		},
		Env:      map[string]string{"TOKEN": "hunter2-tables-secret", "MODE": "test"},
		Ports:    []sandbox.Port{{Port: 8080, Protocol: sandbox.TCP}, {Port: 53, Protocol: sandbox.UDP}},
		Limits:   sandbox.Limits{CPUMillis: 500},
		Isolated: true,
		Labels:   map[string]string{"team": "a", "env": "ci"},
	}
}

func tablesEffectiveLimits() sandbox.Limits {
	return sandbox.Limits{CPUMillis: 500, MemoryBytes: 1 << 30, PIDs: 256, DiskBytes: 2 << 30}
}

func tablesSandboxRow(t *testing.T, id string, d sandbox.Declaration) sandboxRow {
	t.Helper()
	row, err := newSandboxRow(tablesTestTenant, id, d, tablesEffectiveLimits(), 1_700_000_000_123)
	if err != nil {
		t.Fatalf("building the row of %s: %v", id, err)
	}
	return row
}

func tablesCommandRow(t *testing.T, id, sandboxID string, spec sandbox.CommandSpec) commandRow {
	t.Helper()
	row, err := newCommandRow(tablesTestTenant, id, sandboxID, spec, 30*time.Second, 1_700_000_001_000)
	if err != nil {
		t.Fatalf("building the command row %s: %v", id, err)
	}
	return row
}

func tablesCreate(t *testing.T, database sandboxDatabase, value any) error {
	t.Helper()
	return database.session(t).Create(value).Error
}

// TestMigrationsApply checks that the migrations create the four tables with
// exactly the expected columns, and that the slot table takes a deployment row
// and tenant rows but refuses a second deployment row.
func TestMigrationsApply(t *testing.T) {
	want := map[string][]string{
		sandboxesTable: {
			"tenant_id", "id", "state", "idempotency_key", "image", "uid", "gid", "mounts", "env", "ports",
			"limits", "isolated", "declared_limits", "suspend_reason", "suspended_at", "published",
			"generation", "lease_holder", "lease_until", "created_at", "updated_at",
			"calls", "calls_holder", "calls_lease_until", "resume_pending", "arch", "preparation",
		},
		labelsTable: {"tenant_id", "sandbox_id", "key", "value"},
		commandsTable: {
			"tenant_id", "id", "sandbox_id", "idempotency_key", "argv", "dir", "timeout", "declared_timeout",
			"stdin", "tty", "state", "reason", "exit_code", "no_output", "oom_killed", "started_at",
			"finished_at", "attempted_at",
		},
		slotsTable: {"scope", "running"},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		for table, columns := range want {
			got := columnNamesOf(t, database, table)
			slices.Sort(got)
			expected := slices.Clone(columns)
			slices.Sort(expected)
			if !slices.Equal(got, expected) {
				t.Errorf("table %s has the columns %v, want %v", table, got, expected)
			}
		}

		if err := tablesCreate(t, database, &slotRow{Scope: deploymentScope, Running: 0}); err != nil {
			t.Fatalf("inserting the deployment-wide slot row: %v", err)
		}
		if err := tablesCreate(t, database, &slotRow{Scope: "acme", Running: 2}); err != nil {
			t.Fatalf("inserting a tenant's slot row: %v", err)
		}
		var slots []slotRow
		if err := database.session(t).Order("scope").Find(&slots).Error; err != nil {
			t.Fatalf("reading the slot rows: %v", err)
		}
		if !reflect.DeepEqual(slots, []slotRow{{Scope: deploymentScope, Running: 0}, {Scope: "acme", Running: 2}}) {
			t.Errorf("the slot rows read back as %+v", slots)
		}
		rec := &reconcileSQLErrors{}
		err := database.session(t).Session(&gorm.Session{Logger: rec}).Create(&slotRow{Scope: deploymentScope, Running: 1}).Error
		if !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Errorf("a second deployment-wide row was not refused as a duplicate key: %v", err)
		}
		if got := rec.failures(); len(got) != 1 || !errors.Is(got[0], gorm.ErrDuplicatedKey) {
			t.Errorf("the refused row failed %v, want one statement failing with gorm.ErrDuplicatedKey", got)
		}
	})
}

// TestCallsColumnsDefaults checks that a sandbox row written with only the
// columns that existed before the calls, event and architecture columns reads
// back the five new columns at their defaults, and that a row built by
// newSandboxRow stores the same values.
func TestCallsColumnsDefaults(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		err := database.session(t).Exec(
			"INSERT INTO sandboxes (id, tenant_id, state, image, uid, gid, mounts, env, ports, limits, "+
				"isolated, declared_limits, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			"sbx-old", string(tablesTestTenant), rowStateRunning, "alpine:3.20", 1000, 1000, "[]", "{}", "[]", "{}",
			false, "{}", 1_700_000_000_000, 1_700_000_000_000,
		).Error
		if err != nil {
			t.Fatalf("inserting a row with the earlier columns only: %v", err)
		}
		fresh := tablesSandboxRow(t, "sbx-new", tablesDeclaration())
		if err = tablesCreate(t, database, &fresh); err != nil {
			t.Fatalf("inserting a row built by newSandboxRow: %v", err)
		}

		for _, id := range []string{"sbx-old", "sbx-new"} {
			var got sandboxRow
			err = database.session(t).
				Select("calls", "calls_holder", "calls_lease_until", "resume_pending", "arch").
				Where("id = ?", id).Take(&got).Error
			if err != nil {
				t.Fatalf("reading the new columns of %s: %v", id, err)
			}
			if got.Calls || got.CallsHolder != "" || got.CallsLeaseUntil != 0 || got.ResumePending || got.Arch != "" {
				t.Errorf("%s reads calls=%v holder=%q lease_until=%d resume_pending=%v arch=%q, want the defaults",
					id, got.Calls, got.CallsHolder, got.CallsLeaseUntil, got.ResumePending, got.Arch)
			}
		}

		set := map[string]any{
			"calls": true, "calls_holder": "mark", "calls_lease_until": int64(42), "resume_pending": true, "arch": "arm64",
		}
		if err = database.session(t).Model(&sandboxRow{}).Where("id = ?", "sbx-old").Updates(set).Error; err != nil {
			t.Fatalf("writing the new columns: %v", err)
		}
		var written sandboxRow
		err = database.session(t).
			Select("calls", "calls_holder", "calls_lease_until", "resume_pending", "arch").
			Where("id = ?", "sbx-old").Take(&written).Error
		if err != nil {
			t.Fatalf("reading the written columns: %v", err)
		}
		if !written.Calls || written.CallsHolder != "mark" || written.CallsLeaseUntil != 42 ||
			!written.ResumePending || written.Arch != "arm64" {
			t.Errorf("the written columns read back as %+v", written)
		}
	})
}

// TestPreparationColumnDefault checks that a sandbox row written without the
// preparation column stores the default, the text of no preparation items.
func TestPreparationColumnDefault(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		err := database.session(t).Exec(
			"INSERT INTO sandboxes (id, tenant_id, state, image, uid, gid, mounts, env, ports, limits, "+
				"isolated, declared_limits, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			"sbx-old", string(tablesTestTenant), rowStateRunning, "alpine:3.20", 1000, 1000, "[]", "{}", "[]", "{}",
			false, "{}", 1_700_000_000_000, 1_700_000_000_000,
		).Error
		if err != nil {
			t.Fatalf("inserting a row without the preparation column: %v", err)
		}
		columns := map[string]any{}
		if err = database.session(t).Raw("SELECT * FROM "+sandboxesTable+" WHERE id = ?", "sbx-old").
			Scan(&columns).Error; err != nil {
			t.Fatalf("reading the row's columns: %v", err)
		}
		if got := fmt.Sprintf("%s", columns["preparation"]); got != "{}" {
			t.Errorf("preparation = %s, want the default {}", got)
		}
	})
}

// TestRowCodecs checks that sandbox and command rows round-trip into their
// caller-facing views, that unwritten and empty published lists stay distinct,
// and that undecodable columns are internal errors.
func TestRowCodecs(t *testing.T) {
	t.Run("sandbox round trip", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openSandboxDatabase(t, e)
			d := tablesDeclaration()
			d.Preparation = sandbox.Preparation{
				Passwd: &sandbox.PasswdEntry{Name: "agent", Home: "/", Shell: "/bin/sh"},
				Links:  []sandbox.Link{{Name: "git", Target: "/work/bin/git"}},
			}
			row := tablesSandboxRow(t, "sbx-1", d)
			labels := newLabelRows(tablesTestTenant, "sbx-1", d.Labels)
			if err := tablesCreate(t, database, &row); err != nil {
				t.Fatalf("inserting the sandbox row: %v", err)
			}
			if err := tablesCreate(t, database, &labels); err != nil {
				t.Fatalf("inserting the label rows: %v", err)
			}

			var stored sandboxRow
			if err := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, "sbx-1").Take(&stored).Error; err != nil {
				t.Fatalf("reading the sandbox row: %v", err)
			}
			var storedLabels []labelRow
			if err := database.session(t).Where("tenant_id = ? AND sandbox_id = ?", tablesTestTenant, "sbx-1").
				Find(&storedLabels).Error; err != nil {
				t.Fatalf("reading the label rows: %v", err)
			}

			got, err := stored.view(storedLabels)
			if err != nil {
				t.Fatalf("view: %v", err)
			}
			created := time.UnixMilli(1_700_000_000_123).UTC()
			want := sandbox.Sandbox{
				ID: "sbx-1", State: sandbox.StateRunning, IdempotencyKey: "key-1", Image: d.Image, User: d.User,
				Mounts: d.Mounts, Ports: d.Ports, Limits: tablesEffectiveLimits(), Isolated: true,
				Preparation: d.Preparation, Labels: d.Labels, CreatedAt: created, UpdatedAt: created,
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("view = %+v\nwant %+v", got, want)
			}
			if got.Published != nil {
				t.Errorf("a running row that has had nothing written has Published %v, want nil", got.Published)
			}
			var declared sandbox.Limits
			if declared, err = decodeColumnValue[sandbox.Limits]("sbx-1", "declared_limits", stored.DeclaredLimits); err != nil {
				t.Fatalf("decoding declared_limits: %v", err)
			}
			if declared != d.Limits {
				t.Errorf("declared_limits = %+v, want the declaration's %+v", declared, d.Limits)
			}

			supervisors := map[string][]byte{"amd64": []byte("sup")}
			inst, err := stored.instance(7, supervisors)
			if err != nil {
				t.Fatalf("instance: %v", err)
			}
			wantInst := sandbox.Instance{
				SandboxID: "sbx-1", Image: d.Image, User: d.User, Mounts: d.Mounts, Env: d.Env, Ports: d.Ports,
				Limits: tablesEffectiveLimits(), Isolated: true, Preparation: d.Preparation, Generation: 7,
				Supervisor: supervisors,
			}
			if !reflect.DeepEqual(inst, wantInst) {
				t.Errorf("instance = %+v\nwant %+v", inst, wantInst)
			}
		})
	})

	t.Run("published distinguishes unwritten from empty", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openSandboxDatabase(t, e)
			unwritten := tablesSandboxRow(t, "sbx-null", sandbox.Declaration{Image: "alpine"})
			empty := tablesSandboxRow(t, "sbx-empty", sandbox.Declaration{Image: "alpine"})
			filled := tablesSandboxRow(t, "sbx-filled", sandbox.Declaration{Image: "alpine"})
			text, err := encodeColumnValue("published", []sandbox.PublishedPort{})
			if err != nil {
				t.Fatal(err)
			}
			empty.Published = &text
			list := []sandbox.PublishedPort{{Port: 80, Protocol: sandbox.TCP, Host: "127.0.0.1", HostPort: 32768}}
			filledText, err := encodeColumnValue("published", list)
			if err != nil {
				t.Fatal(err)
			}
			filled.Published = &filledText
			for _, row := range []*sandboxRow{&unwritten, &empty, &filled} {
				if err = tablesCreate(t, database, row); err != nil {
					t.Fatalf("inserting %s: %v", row.ID, err)
				}
			}

			read := func(id string) sandbox.Sandbox {
				t.Helper()
				var stored sandboxRow
				if takeErr := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, id).
					Take(&stored).Error; takeErr != nil {
					t.Fatalf("reading %s: %v", id, takeErr)
				}
				var nullColumn bool
				if scanErr := database.session(t).Raw("SELECT published IS NULL FROM "+sandboxesTable+
					" WHERE id = ?", id).Row().Scan(&nullColumn); scanErr != nil {
					t.Fatalf("reading the published column of %s: %v", id, scanErr)
				}
				if nullColumn != (stored.Published == nil) {
					t.Errorf("%s: the column's NULL is %v but the row's Published is %v", id, nullColumn, stored.Published)
				}
				out, viewErr := stored.view(nil)
				if viewErr != nil {
					t.Fatalf("view of %s: %v", id, viewErr)
				}
				return out
			}
			if got := read("sbx-null"); got.Published != nil {
				t.Errorf("an unwritten column viewed as %#v, want nil", got.Published)
			}
			if got := read("sbx-empty"); got.Published == nil || len(got.Published) != 0 {
				t.Errorf("a written empty list viewed as %#v, want a non-nil empty slice", got.Published)
			}
			if got := read("sbx-filled"); !reflect.DeepEqual(got.Published, list) {
				t.Errorf("a written list viewed as %#v, want %#v", got.Published, list)
			}
		})
	})

	t.Run("command round trip", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openSandboxDatabase(t, e)
			spec := sandbox.CommandSpec{
				IdempotencyKey: "run-1", Argv: []string{"sh", "-c", "echo hi"}, Dir: "/work",
				Timeout: 0, Stdin: true, NoOutput: true, TTY: &sandbox.TerminalSize{Rows: 24, Cols: 80},
			}
			row := tablesCommandRow(t, "cmd-1", "sbx-1", spec)
			plain := tablesCommandRow(t, "cmd-2", "sbx-1", sandbox.CommandSpec{Argv: []string{"true"}})
			for _, r := range []*commandRow{&row, &plain} {
				if err := tablesCreate(t, database, r); err != nil {
					t.Fatalf("inserting %s: %v", r.ID, err)
				}
			}
			var stored commandRow
			if err := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, "cmd-1").Take(&stored).Error; err != nil {
				t.Fatalf("reading the command row: %v", err)
			}
			got, err := stored.view()
			if err != nil {
				t.Fatalf("view: %v", err)
			}
			want := sandbox.Command{
				ID: "cmd-1", SandboxID: "sbx-1", IdempotencyKey: "run-1", Argv: spec.Argv, Dir: "/work",
				Timeout: 30 * time.Second, Stdin: true, TTY: &sandbox.TerminalSize{Rows: 24, Cols: 80},
				State: sandbox.CommandRunning, NoOutput: true, StartedAt: time.UnixMilli(1_700_000_001_000).UTC(),
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("view = %+v\nwant %+v", got, want)
			}
			if stored.DeclaredTimeout != 0 || stored.Timeout != 30_000 {
				t.Errorf("timeouts = %d and %d ms, want the declared 0 and the effective 30000", stored.DeclaredTimeout, stored.Timeout)
			}

			var bare commandRow
			if err = database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, "cmd-2").Take(&bare).Error; err != nil {
				t.Fatalf("reading the plain command row: %v", err)
			}
			if bare.TTY != nil || bare.IdempotencyKey != nil {
				t.Errorf("a command without a tty or key stored %v and %v, want NULLs", bare.TTY, bare.IdempotencyKey)
			}
			view, err := bare.view()
			if err != nil || view.TTY != nil || view.IdempotencyKey != "" || view.Dir != "" {
				t.Errorf("plain view = %+v, %v", view, err)
			}
		})
	})

	t.Run("a finished command shows its end", func(t *testing.T) {
		finishedAt := int64(1_700_000_009_000)
		row := tablesCommandRow(t, "c", "s", sandbox.CommandSpec{Argv: []string{"true"}})
		row.State = rowCommandFinished
		row.Reason = string(sandbox.ReasonExited)
		row.ExitCode = 3
		row.FinishedAt = &finishedAt
		got, err := row.view()
		if err != nil {
			t.Fatal(err)
		}
		if got.State != sandbox.CommandFinished || got.Reason != sandbox.ReasonExited || got.ExitCode != 3 ||
			got.FinishedAt == nil || !got.FinishedAt.Equal(time.UnixMilli(finishedAt)) {
			t.Errorf("finished view = %+v", got)
		}
		row.State = rowCommandRunning
		if got, err = row.view(); err != nil || got.Reason != "" {
			t.Errorf("a running command's view carries reason %q, err %v", got.Reason, err)
		}
	})

	t.Run("a column that does not decode is an internal error", func(t *testing.T) {
		good := tablesSandboxRow(t, "bad", tablesDeclaration())
		corrupt := map[string]func(r *sandboxRow){
			"mounts": func(r *sandboxRow) { r.Mounts = "{not json" },
			"env":    func(r *sandboxRow) { r.Env = `["a"]` },
			"ports":  func(r *sandboxRow) { r.Ports = "" },
			"limits": func(r *sandboxRow) { r.Limits = `"x"` },
			"uid":    func(r *sandboxRow) { r.UID = -1 },
			"gid":    func(r *sandboxRow) { r.GID = 1 << 40 },
			"state":  func(r *sandboxRow) { r.State = "paused" },
		}
		for name, damage := range corrupt {
			row := good
			damage(&row)
			_, viewErr := row.view(nil)
			_, instanceErr := row.instance(1, nil)
			if viewErr == nil {
				t.Errorf("%s: view accepted the damaged row", name)
			}
			if name != "state" && instanceErr == nil {
				t.Errorf("%s: instance accepted the damaged row", name)
			}
			for _, err := range []error{viewErr, instanceErr} {
				for _, sentinel := range tablesSentinels {
					if errors.Is(err, sentinel) {
						t.Errorf("%s: the decode failure wraps the sentinel %v", name, sentinel)
					}
				}
			}
		}
		published := "nope"
		withPublished := good
		withPublished.Published = &published
		if _, err := withPublished.view(nil); err == nil || !strings.Contains(err.Error(), "published") {
			t.Errorf("a damaged published column: %v", err)
		}

		cmd := tablesCommandRow(t, "c", "s", sandbox.CommandSpec{Argv: []string{"x"}, TTY: &sandbox.TerminalSize{Rows: 1, Cols: 1}})
		argv := cmd
		argv.Argv = "not json"
		tty := cmd
		badTTY := "{"
		tty.TTY = &badTTY
		state := cmd
		state.State = "done"
		for name, row := range map[string]commandRow{"argv": argv, "tty": tty, "state": state} {
			_, err := row.view()
			if err == nil {
				t.Errorf("command %s: view accepted the damaged row", name)
			}
			for _, sentinel := range tablesSentinels {
				if errors.Is(err, sentinel) {
					t.Errorf("command %s: the decode failure wraps the sentinel %v", name, sentinel)
				}
			}
		}
	})

	t.Run("empty lists and maps share one spelling", func(t *testing.T) {
		a := tablesSandboxRow(t, "a", sandbox.Declaration{Image: "alpine"})
		b := tablesSandboxRow(t, "b", sandbox.Declaration{
			Image: "alpine", Mounts: []sandbox.Mount{}, Env: map[string]string{}, Ports: []sandbox.Port{},
		})
		if a.Mounts != b.Mounts || a.Env != b.Env || a.Ports != b.Ports {
			t.Errorf("nil and empty store differently: %q %q %q against %q %q %q",
				a.Mounts, a.Env, a.Ports, b.Mounts, b.Env, b.Ports)
		}
	})

	t.Run("empty columns decode to nil", func(t *testing.T) {
		empty := tablesSandboxRow(t, "empty", sandbox.Declaration{
			Image: "alpine", Mounts: []sandbox.Mount{}, Env: map[string]string{}, Ports: []sandbox.Port{},
		})
		for name, row := range map[string]sandboxRow{
			"nil declaration":   tablesSandboxRow(t, "nil", sandbox.Declaration{Image: "alpine"}),
			"empty declaration": empty,
		} {
			view, err := row.view(nil)
			if err != nil {
				t.Fatalf("%s: view: %v", name, err)
			}
			if view.Mounts != nil || view.Ports != nil {
				t.Errorf("%s: view has Mounts %#v and Ports %#v, want nil", name, view.Mounts, view.Ports)
			}
			inst, err := row.instance(1, nil)
			if err != nil {
				t.Fatalf("%s: instance: %v", name, err)
			}
			if inst.Mounts != nil || inst.Ports != nil || inst.Env != nil {
				t.Errorf("%s: instance has Mounts %#v, Ports %#v and Env %#v, want nil",
					name, inst.Mounts, inst.Ports, inst.Env)
			}
		}
		cmd := tablesCommandRow(t, "c", "s", sandbox.CommandSpec{Argv: []string{}})
		if got, err := cmd.view(); err != nil || got.Argv != nil {
			t.Errorf("a command with no argv viewed as %#v, %v; want nil", got.Argv, err)
		}
	})
}

// TestIdempotencyIndexesCoverLiveRowsOnly checks that an idempotency key is
// unique only among live sandboxes and among the commands of one sandbox, so
// destroyed and keyless rows never collide.
func TestIdempotencyIndexesCoverLiveRowsOnly(t *testing.T) {
	keyed := func(t *testing.T, id, key, state string) sandboxRow {
		t.Helper()
		row := tablesSandboxRow(t, id, sandbox.Declaration{Image: "alpine", IdempotencyKey: key})
		row.State = state
		return row
	}
	commandOf := func(t *testing.T, id, sandboxID, key string) commandRow {
		t.Helper()
		return tablesCommandRow(t, id, sandboxID, sandbox.CommandSpec{Argv: []string{"x"}, IdempotencyKey: key})
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		insert := func(value any) error { return tablesCreate(t, database, value) }
		mustInsert := func(value any) {
			t.Helper()
			if err := insert(value); err != nil {
				t.Fatalf("inserting %T: %v", value, err)
			}
		}

		live, second := keyed(t, "s1", "k", rowStateRunning), keyed(t, "s2", "k", rowStateSuspended)
		mustInsert(&live)
		liveRec := &reconcileSQLErrors{}
		if err := database.session(t).Session(&gorm.Session{Logger: liveRec}).Create(&second).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Errorf("two live sandboxes with one key: %v, want a duplicate key", err)
		}
		if got := liveRec.failures(); len(got) != 1 || !errors.Is(got[0], gorm.ErrDuplicatedKey) {
			t.Errorf("the refused sandbox failed %v, want one statement failing with gorm.ErrDuplicatedKey", got)
		}

		tombstone := keyed(t, "s3", "k", rowStateDestroyed)
		if err := insert(&tombstone); err != nil {
			t.Errorf("a tombstone beside a live row with the same key: %v", err)
		}
		another := keyed(t, "s4", "k", rowStateDestroyed)
		if err := insert(&another); err != nil {
			t.Errorf("a second tombstone with the same key: %v", err)
		}
		otherKey := keyed(t, "s5", "other", rowStateRunning)
		mustInsert(&otherKey)
		for _, id := range []string{"n1", "n2"} {
			row := keyed(t, id, "", rowStateRunning)
			if err := insert(&row); err != nil {
				t.Errorf("keyless sandbox %s: %v", id, err)
			}
		}
		if err := database.session(t).Model(&sandboxRow{}).Where("tenant_id = ? AND id = ?", tablesTestTenant, "s1").
			Update("state", rowStateDestroyed).Error; err != nil {
			t.Fatalf("burying the live row: %v", err)
		}
		revived := keyed(t, "s6", "k", rowStateRunning)
		if err := insert(&revived); err != nil {
			t.Errorf("a live row reusing the key of a destroyed one: %v", err)
		}

		cmd := commandOf(t, "c1", "s5", "run")
		mustInsert(&cmd)
		dup := commandOf(t, "c2", "s5", "run")
		commandRec := &reconcileSQLErrors{}
		if err := database.session(t).Session(&gorm.Session{Logger: commandRec}).Create(&dup).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
			t.Errorf("two commands with one key in one sandbox: %v, want a duplicate key", err)
		}
		if got := commandRec.failures(); len(got) != 1 || !errors.Is(got[0], gorm.ErrDuplicatedKey) {
			t.Errorf("the refused command failed %v, want one statement failing with gorm.ErrDuplicatedKey", got)
		}
		elsewhere := commandOf(t, "c3", "s6", "run")
		if err := insert(&elsewhere); err != nil {
			t.Errorf("the same command key in another sandbox: %v", err)
		}
		for _, id := range []string{"c4", "c5"} {
			row := commandOf(t, id, "s5", "")
			if err := insert(&row); err != nil {
				t.Errorf("keyless command %s: %v", id, err)
			}
		}
	})
}

// TestEncryptedColumnsHoldNoPlaintext checks that sandbox environment variables
// and command arguments and directories are stored encrypted and read back
// intact, while the control columns stay plain.
func TestEncryptedColumnsHoldNoPlaintext(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		d := tablesDeclaration()
		row := tablesSandboxRow(t, "sbx-enc", d)
		spec := sandbox.CommandSpec{Argv: []string{"curl", "--header", "x-tables-secret-arg"}, Dir: "/srv/tables-secret-dir"}
		cmd := tablesCommandRow(t, "cmd-enc", "sbx-enc", spec)
		for _, value := range []any{&row, &cmd} {
			if err := tablesCreate(t, database, value); err != nil {
				t.Fatalf("inserting %T: %v", value, err)
			}
		}

		raw := func(table, column, id string) string {
			t.Helper()
			var text string
			if err := database.session(t).Raw("SELECT "+column+" FROM "+table+" WHERE id = ?", id).Row().Scan(&text); err != nil {
				t.Fatalf("reading %s.%s raw: %v", table, column, err)
			}
			return text
		}
		cases := []struct{ table, column, id, plain string }{
			{sandboxesTable, "env", "sbx-enc", "hunter2-tables-secret"},
			{commandsTable, "argv", "cmd-enc", "x-tables-secret-arg"},
			{commandsTable, "dir", "cmd-enc", "tables-secret-dir"},
		}
		for _, c := range cases {
			stored := raw(c.table, c.column, c.id)
			if stored == "" {
				t.Errorf("%s.%s holds an empty string, want ciphertext", c.table, c.column)
			}
			if strings.Contains(stored, c.plain) {
				t.Errorf("%s.%s holds the plaintext %q: %q", c.table, c.column, c.plain, stored)
			}
		}
		for _, column := range []string{"mounts", "image"} {
			if raw(sandboxesTable, column, "sbx-enc") == "" {
				t.Errorf("sandboxes.%s is empty; the control column should hold its plain value", column)
			}
		}

		var back sandboxRow
		if err := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, "sbx-enc").Take(&back).Error; err != nil {
			t.Fatal(err)
		}
		if inst, err := back.instance(1, nil); err != nil || !reflect.DeepEqual(inst.Env, d.Env) {
			t.Errorf("the sealed env reads back as %v, %v; want %v", inst.Env, err, d.Env)
		}
		var backCmd commandRow
		if err := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, "cmd-enc").Take(&backCmd).Error; err != nil {
			t.Fatal(err)
		}
		if view, err := backCmd.view(); err != nil || view.Dir != spec.Dir || !slices.Equal(view.Argv, spec.Argv) {
			t.Errorf("the sealed command reads back as %+v, %v", view, err)
		}
	})
}

// TestStatementsFor checks that statements exist only for known dialects, that
// PostgreSQL locks rows and SQLite does not, and that the database's clock
// expression yields epoch milliseconds.
func TestStatementsFor(t *testing.T) {
	t.Run("unknown dialect", func(t *testing.T) {
		if _, err := statementsFor(db.Dialect("mysql")); err == nil {
			t.Error("an unknown dialect got statements")
		}
	})
	t.Run("lock", func(t *testing.T) {
		pg, err := statementsFor(db.Postgres)
		if err != nil || pg.Lock != " FOR UPDATE" {
			t.Errorf("PostgreSQL: lock %q, err %v", pg.Lock, err)
		}
		lite, err := statementsFor(db.SQLite)
		if err != nil || lite.Lock != "" {
			t.Errorf("SQLite: lock %q, err %v", lite.Lock, err)
		}
	})
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		stmts, err := statementsFor(database.Dialect())
		if err != nil {
			t.Fatal(err)
		}
		var now int64
		before := time.Now().UnixMilli()
		if err = database.session(t).Raw("SELECT " + stmts.Now).Row().Scan(&now); err != nil {
			t.Fatalf("evaluating Now: %v", err)
		}
		slack := coretest.Scale(time.Minute).Milliseconds()
		if now < before-slack || now > time.Now().UnixMilli()+slack {
			t.Errorf("Now = %d, which is not near the process clock %d", now, before)
		}
		if now < 1_600_000_000_000 {
			t.Errorf("Now = %d is not epoch milliseconds", now)
		}
	})
}

// TestSandboxViewByState checks that a sandbox row's view carries the
// suspension only while suspended and the published ports only while running,
// and that a destroyed row has no view.
func TestSandboxViewByState(t *testing.T) {
	at := int64(1_700_000_005_000)
	published := `[{"Port":80,"Protocol":"tcp","Host":"h","HostPort":1}]`
	staleRow := func(id, state string) sandboxRow {
		row := tablesSandboxRow(t, id, sandbox.Declaration{Image: "alpine"})
		row.State = state
		row.SuspendReason = string(sandbox.SuspendRequested)
		row.SuspendedAt = &at
		row.Published = &published
		return row
	}

	t.Run("suspended keeps the suspension and drops Published", func(t *testing.T) {
		row := staleRow("s", rowStateSuspended)
		row.SuspendReason = string(sandbox.SuspendForced)
		got, err := row.view(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != sandbox.StateSuspended || got.SuspendReason != sandbox.SuspendForced ||
			got.SuspendedAt == nil || !got.SuspendedAt.Equal(time.UnixMilli(at)) {
			t.Errorf("a suspended row lost its suspension: %+v", got)
		}
		if got.Published != nil {
			t.Errorf("a suspended row carries Published %v", got.Published)
		}
	})

	t.Run("running keeps Published and drops the last suspension", func(t *testing.T) {
		row := staleRow("r", rowStateRunning)
		got, err := row.view(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != sandbox.StateRunning {
			t.Errorf("State = %q, want running", got.State)
		}
		if got.SuspendReason != "" || got.SuspendedAt != nil {
			t.Errorf("a running row carries the last suspension: %q %v", got.SuspendReason, got.SuspendedAt)
		}
		if len(got.Published) != 1 {
			t.Errorf("a running row's Published = %v, want one entry", got.Published)
		}
	})

	t.Run("destroyed has no view", func(t *testing.T) {
		row := staleRow("d", rowStateDestroyed)
		if _, err := row.view(nil); err == nil {
			t.Error("a tombstone has a caller-facing view")
		}
	})
}

// TestFinishCommands checks that finishing commands marks only the named, or
// all, running commands of one sandbox as finished, leaving other sandboxes,
// tenants and finished commands alone.
func TestFinishCommands(t *testing.T) {
	stmts := func(t *testing.T, database sandboxDatabase) statements {
		t.Helper()
		out, err := statementsFor(database.Dialect())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	spec := sandbox.CommandSpec{Argv: []string{"x"}}
	// seed inserts four running commands of sbx-1, one already finished command of
	// sbx-1, a running command of sbx-2 and a running command of another tenant's
	// sandbox with the same identifier.
	seed := func(t *testing.T, database sandboxDatabase) {
		t.Helper()
		rows := []commandRow{
			tablesCommandRow(t, "c1", "sbx-1", spec),
			tablesCommandRow(t, "c2", "sbx-1", spec),
			tablesCommandRow(t, "c3", "sbx-1", spec),
			tablesCommandRow(t, "c4", "sbx-1", spec),
			tablesCommandRow(t, "done", "sbx-1", spec),
			tablesCommandRow(t, "other-sandbox", "sbx-2", spec),
		}
		rows[4].State = rowCommandFinished
		rows[4].Reason = string(sandbox.ReasonExited)
		rows[4].ExitCode = 3
		finishedAt := int64(1_700_000_002_000)
		rows[4].FinishedAt = &finishedAt
		other, err := newCommandRow("globex", "other-tenant", "sbx-1", spec, 30*time.Second, 1_700_000_001_000)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, other)
		for i := range rows {
			if err = tablesCreate(t, database, &rows[i]); err != nil {
				t.Fatalf("inserting %s: %v", rows[i].ID, err)
			}
		}
	}
	stateOf := func(t *testing.T, database sandboxDatabase, tenantID, id string) commandRow {
		t.Helper()
		var row commandRow
		if err := database.session(t).Where("tenant_id = ? AND id = ?", tenantID, id).Take(&row).Error; err != nil {
			t.Fatalf("reading %s: %v", id, err)
		}
		return row
	}

	contexts := []struct {
		name string
		ctx  func(t *testing.T, database sandboxDatabase) context.Context
	}{
		{"without a tenant", func(t *testing.T, _ sandboxDatabase) context.Context { return t.Context() }},
		{"tenant bound", func(t *testing.T, database sandboxDatabase) context.Context {
			return database.enter(t, string(tablesTestTenant))
		}},
		{"cross tenant", func(t *testing.T, _ sandboxDatabase) context.Context { return tenant.CrossTenant(t.Context()) }},
	}
	for _, c := range contexts {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				database := openSandboxDatabase(t, e)
				s := stmts(t, database)
				seed(t, database)
				tx := database.DB().WithContext(c.ctx(t, database))
				tenantID := string(tablesTestTenant)

				before := time.Now().UnixMilli()
				n, err := s.finishCommands(tx, tenantID, "sbx-1", sandbox.ReasonLost, []string{"c1", "c2", "done", "missing"})
				if err != nil {
					t.Fatal(err)
				}
				if n != 2 {
					t.Errorf("finishing named commands changed %d rows, want 2 (c1, c2)", n)
				}
				slack := coretest.Scale(time.Minute).Milliseconds()
				for _, id := range []string{"c1", "c2"} {
					row := stateOf(t, database, tenantID, id)
					if row.State != rowCommandFinished || row.Reason != string(sandbox.ReasonLost) ||
						row.FinishedAt == nil || *row.FinishedAt < before-slack || *row.FinishedAt > time.Now().UnixMilli()+slack {
						t.Errorf("%s after finishing: state %q, reason %q, finished_at %v", id, row.State, row.Reason, row.FinishedAt)
					}
					if row.ExitCode != 0 || row.OOMKilled {
						t.Errorf("%s: a result column moved: exit %d, oom %v", id, row.ExitCode, row.OOMKilled)
					}
				}
				done := stateOf(t, database, tenantID, "done")
				if done.Reason != string(sandbox.ReasonExited) || done.ExitCode != 3 ||
					done.FinishedAt == nil || *done.FinishedAt != 1_700_000_002_000 {
					t.Errorf("an already finished command was rewritten: %+v", done)
				}
				for _, id := range []string{"c3", "c4"} {
					if row := stateOf(t, database, tenantID, id); row.State != rowCommandRunning {
						t.Errorf("%s was not named but is %q", id, row.State)
					}
				}

				n, err = s.finishCommands(tx, tenantID, "sbx-1", sandbox.ReasonLost, []string{"c1"})
				if err != nil || n != 0 {
					t.Errorf("finishing an already finished command: %d rows, %v; want 0, nil", n, err)
				}

				n, err = s.finishCommands(tx, tenantID, "sbx-1", sandbox.ReasonDestroyed, nil)
				if err != nil {
					t.Fatal(err)
				}
				if n != 2 {
					t.Errorf("finishing without ids changed %d rows, want 2 (c3, c4)", n)
				}
				if row := stateOf(t, database, tenantID, "c3"); row.Reason != string(sandbox.ReasonDestroyed) {
					t.Errorf("c3 reason %q, want destroyed", row.Reason)
				}
				if row := stateOf(t, database, tenantID, "c1"); row.Reason != string(sandbox.ReasonLost) {
					t.Errorf("c1 reason was rewritten to %q", row.Reason)
				}
				for _, other := range []struct{ tenant, id string }{{tenantID, "other-sandbox"}, {"globex", "other-tenant"}} {
					if row := stateOf(t, database, other.tenant, other.id); row.State != rowCommandRunning {
						t.Errorf("%s/%s belongs to another sandbox or tenant but is %q", other.tenant, other.id, row.State)
					}
				}
			})
		})
	}
}
