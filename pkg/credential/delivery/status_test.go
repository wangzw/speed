package delivery

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// statusFilePath is the path of the file item of statusPlan.
const statusFilePath = "/etc/tool/config.json"

// statusPlan is a plan with a file, a git-credential helper and an ssh-agent
// helper, whose delivery rows statusDeliveredRows lists.
func statusPlan() Plan {
	return withItems(validPlan(),
		fileItem(statusFilePath, marked("${tok.token}")),
		routedHelper(planHelperPath, protocolGit, map[string]string{
			"username": marked("${tok.user}"),
			"password": marked("${tok.token}"),
		}),
		agentHelper(planAgentPath, planSocket, "${ssh.key}"),
	)
}

// statusRow returns a delivery row of applyEnv that is delivered: what it
// should hold is what it holds, and the content is known.
func statusRow(class, rowPath, socket string) deliveryRow {
	digest := "digest:" + class + ":" + rowPath
	return deliveryRow{
		TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID,
		Class: class, Path: rowPath, Socket: socket,
		DesiredDigest: digest, WrittenDigest: digest, Versions: `{"tok":3}`,
	}
}

// statusPlaceholderRow returns the row that remembers a failure event was
// published for an item that has nothing written: both digests are empty.
func statusPlaceholderRow(class, rowPath string) deliveryRow {
	return deliveryRow{
		TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID,
		Class: class, Path: rowPath, Reason: "write-failed", FailureNotified: true,
	}
}

// statusDeliveredRows lists the six delivery rows of statusPlan.
func statusDeliveredRows() []deliveryRow {
	return []deliveryRow{
		statusRow(classFile, statusFilePath, ""),
		statusRow(classHelper, planHelperPath, ""),
		statusRow(classConf, planHelperPath+".conf", ""),
		statusRow(classHelper, planAgentPath, ""),
		statusRow(classConf, planAgentPath+".conf", ""),
		statusRow(classSocket, planAgentPath, planSocket),
	}
}

// statusSeed writes the plan row of applyEnv as Apply leaves it, with the
// recorded directories, and the delivery rows.
func statusSeed(t *testing.T, td *testDeliveries, p Plan, withdrawn bool, dirs []dirRecord, rows ...deliveryRow) {
	t.Helper()
	stored := p
	stored.Dirs, stored.User = nil, nil
	encoded, err := encodePlan(stored)
	if err != nil {
		t.Fatalf("encoding the plan: %v", err)
	}
	recorded, err := encodeDirs(dirs)
	if err != nil {
		t.Fatalf("encoding the directories: %v", err)
	}
	row := planRow{
		TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID,
		Plan: encoded, Dirs: recorded, PlanVersion: 1, Withdrawn: withdrawn,
	}
	if err = td.database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding the plan row: %v", err)
	}
	for _, r := range rows {
		if err = td.database.session(t).Create(&r).Error; err != nil {
			t.Fatalf("seeding the %s row %q: %v", r.Class, r.Path, err)
		}
	}
}

// statusUpdateRow changes the columns of the delivery row of class and path.
func statusUpdateRow(t *testing.T, td *testDeliveries, class, rowPath string, columns map[string]any) {
	t.Helper()
	res := td.database.session(t).Model(&deliveryRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ? AND class = ? AND path = ?",
			applyTenant, applyEnv.Kind, applyEnv.ID, class, rowPath).
		Updates(columns)
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("updating the %s row %q: %d rows, %v", class, rowPath, res.RowsAffected, res.Error)
	}
}

// statusRowsOf reads the delivery rows of applyEnv.
func statusRowsOf(t *testing.T, td *testDeliveries) []deliveryRow {
	t.Helper()
	var rows []deliveryRow
	if err := td.database.session(t).
		Where("tenant_id = ? AND kind = ? AND id = ?", applyTenant, applyEnv.Kind, applyEnv.ID).
		Order("class, path").Find(&rows).Error; err != nil {
		t.Fatalf("reading the delivery rows: %v", err)
	}
	return rows
}

// statusOf returns the status of applyEnv and fails the case on an error.
func statusOf(t *testing.T, td *testDeliveries, ctx context.Context) PlanStatus {
	t.Helper()
	got, err := td.d.Status(ctx, applyEnv)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	return got
}

// wantItem fails the case unless item i of got says delivered and reason.
func wantItem(t *testing.T, what string, got PlanStatus, i int, delivered bool, reason string) {
	t.Helper()
	if i >= len(got.Items) {
		t.Fatalf("%s: %d items, want item %d", what, len(got.Items), i)
	}
	if it := got.Items[i]; it.Delivered != delivered || it.Reason != reason {
		t.Errorf("%s: item %d delivered, reason = %v, %q, want %v, %q", what, i, it.Delivered, it.Reason, delivered, reason)
	}
}

// TestStatusFileAndHelperItems checks that an item is delivered exactly when
// each of its rows holds what it should and is known to, and takes the
// versions and the earliest expiry from its rows.
func TestStatusFileAndHelperItems(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		rows := statusDeliveredRows()
		rows[0].ExpiresAt = new(int64(5000))
		rows[1].ExpiresAt = new(int64(3000))
		rows[2].ExpiresAt = new(int64(4000))
		rows[2].Versions = `{"tok":4}`
		rows[3].Versions, rows[4].Versions, rows[5].Versions = `{"ssh":1}`, `{"ssh":1}`, `{"ssh":1}`
		p := statusPlan()
		statusSeed(t, td, p, false, nil, rows...)

		got := statusOf(t, td, ctx)
		if len(got.Items) != len(p.Items) || got.Dirs != nil {
			t.Fatalf("Status gave %d items and dirs %v, want the %d items of the plan and no dirs", len(got.Items), got.Dirs, len(p.Items))
		}
		for i := range got.Items {
			wantItem(t, "all rows delivered", got, i, true, "")
		}
		if want := (map[string]int64{"tok": 4}); !reflect.DeepEqual(got.Items[1].Versions, map[string]int64{"tok": 4}) {
			t.Errorf("the helper's versions = %v, want %v", got.Items[1].Versions, want)
		}
		if want := time.UnixMilli(5000).UTC(); got.Items[0].ExpiresAt == nil || !got.Items[0].ExpiresAt.Equal(want) {
			t.Errorf("the file's expiry = %v, want %v", got.Items[0].ExpiresAt, want)
		}
		if want := time.UnixMilli(3000).UTC(); got.Items[1].ExpiresAt == nil || !got.Items[1].ExpiresAt.Equal(want) {
			t.Errorf("the helper's expiry = %v, want the earliest of its rows, %v", got.Items[1].ExpiresAt, want)
		}
		if got.Items[2].ExpiresAt != nil || !reflect.DeepEqual(got.Items[2].Versions, map[string]int64{"ssh": 1}) {
			t.Errorf("the agent's expiry and versions = %v, %v, want none and ssh 1", got.Items[2].ExpiresAt, got.Items[2].Versions)
		}
		if !reflect.DeepEqual(got.Items[0].Item, p.Items[0]) || !reflect.DeepEqual(got.Items[1].Item, p.Items[1]) {
			t.Error("an item of the status is not the item of the plan")
		}
		if n := td.uses.snapshotCalls.count(); n != 0 {
			t.Errorf("Snapshot was called %d times for delivered items, want never", n)
		}
	})
}

// TestStatusFileAndHelperItemsNotDelivered checks each way a row falls short:
// the written digest differs or is empty, the row is being written, its
// content is uncertain, it has nothing to write, or it does not exist. The
// item owning the row is not delivered and the others are.
func TestStatusFileAndHelperItemsNotDelivered(t *testing.T) {
	cases := []struct {
		name  string
		class string
		path  string
		set   map[string]any
		item  int
	}{
		{"a written digest that differs", classFile, statusFilePath, map[string]any{"written_digest": "old"}, 0},
		{"nothing written", classHelper, planHelperPath, map[string]any{"written_digest": ""}, 1},
		{"a row being written", classConf, planHelperPath + ".conf", map[string]any{"writing": true}, 1},
		{"an uncertain content", classFile, statusFilePath, map[string]any{"uncertain": true}, 0},
		{"nothing that should exist", classFile, statusFilePath, map[string]any{"desired_digest": "", "written_digest": ""}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			td, ctx := applyDeliveries(t, engines[0])
			statusSeed(t, td, statusPlan(), false, nil, statusDeliveredRows()...)
			statusUpdateRow(t, td, c.class, c.path, c.set)
			got := statusOf(t, td, ctx)
			for i := range got.Items {
				if i != c.item {
					wantItem(t, c.name, got, i, true, "")
				} else if got.Items[i].Delivered {
					t.Errorf("%s: item %d is delivered", c.name, i)
				}
			}
		})
	}

	t.Run("a row that does not exist", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		rows := statusDeliveredRows()
		statusSeed(t, td, statusPlan(), false, nil, rows[1])
		got := statusOf(t, td, ctx)
		wantItem(t, "no file row", got, 0, false, string(credential.ReasonPending))
		wantItem(t, "no conf row", got, 1, false, string(credential.ReasonPending))
		wantItem(t, "no row of the agent", got, 2, false, string(credential.ReasonPending))
	})
}

// TestStatusSSHAgentRows checks that an ssh-agent helper is delivered only
// with its helper, its configuration file and its socket row all delivered,
// and that a socket row means nothing to another convention.
func TestStatusSSHAgentRows(t *testing.T) {
	agent := withItems(validPlan(), agentHelper(planAgentPath, planSocket, "${ssh.key}"))
	rows := func() []deliveryRow {
		return []deliveryRow{
			statusRow(classHelper, planAgentPath, ""),
			statusRow(classConf, planAgentPath+".conf", ""),
			statusRow(classSocket, planAgentPath, planSocket),
		}
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		statusSeed(t, td, agent, false, nil, rows()...)
		wantItem(t, "three rows", statusOf(t, td, ctx), 0, true, "")
		statusUpdateRow(t, td, classSocket, planAgentPath, map[string]any{"written_digest": ""})
		wantItem(t, "a socket row without a socket", statusOf(t, td, ctx), 0, false, string(credential.ReasonPending))
		statusUpdateRow(t, td, classSocket, planAgentPath, map[string]any{"written_digest": "digest:socket:" + planAgentPath, "reason": "place-failed"})
		statusUpdateRow(t, td, classSocket, planAgentPath, map[string]any{"uncertain": true})
		wantItem(t, "a socket row that is uncertain", statusOf(t, td, ctx), 0, false, "place-failed")
	})

	for i, missing := range []string{classHelper, classConf, classSocket} {
		td, ctx := applyDeliveries(t, engines[0])
		var kept []deliveryRow
		for _, r := range rows() {
			if r.Class != missing {
				kept = append(kept, r)
			}
		}
		statusSeed(t, td, agent, false, nil, kept...)
		if got := statusOf(t, td, ctx); got.Items[0].Delivered {
			t.Errorf("case %d: an ssh-agent helper without its %s row is delivered", i, missing)
		}
	}

	td, ctx := applyDeliveries(t, engines[0])
	git := withItems(validPlan(), routedHelper(planHelperPath, protocolGit, map[string]string{"username": "u", "password": "p"}))
	statusSeed(t, td, git, false, nil,
		statusRow(classHelper, planHelperPath, ""), statusRow(classConf, planHelperPath+".conf", ""))
	wantItem(t, "a git helper without a socket row", statusOf(t, td, ctx), 0, true, "")
}

// TestStatusReasons checks where the reason of an item that is not delivered
// comes from: the last failure on a row, the reason the core gives for an
// alias the item needs, pending, and the withdrawal.
func TestStatusReasons(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("a failure on a row", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			rows := statusDeliveredRows()
			statusSeed(t, td, statusPlan(), false, nil, rows...)
			statusUpdateRow(t, td, classFile, statusFilePath, map[string]any{"written_digest": "", "reason": "write-failed"})
			td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{State: credential.UseState{
				Outcome: credential.OutcomeNone, Reason: credential.ReasonUpstream,
			}})
			got := statusOf(t, td, ctx)
			wantItem(t, "a row that failed", got, 0, false, "write-failed")
			if n := td.uses.snapshotCalls.count(); n != 0 {
				t.Errorf("Snapshot was called %d times for a failure the row explains, want never", n)
			}
		})

		t.Run("an alias without a value", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil, statusDeliveredRows()...)
			statusUpdateRow(t, td, classFile, statusFilePath, map[string]any{"desired_digest": "", "written_digest": ""})
			statusUpdateRow(t, td, classHelper, planAgentPath, map[string]any{"desired_digest": "", "written_digest": ""})
			td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{State: credential.UseState{
				Outcome: credential.OutcomeNone, Reason: credential.ReasonUpstream,
			}})
			td.uses.setAlias(applyTenant, applyEnv, "ssh", fakeAlias{State: credential.UseState{
				Outcome: credential.OutcomeNone, Reason: credential.ReasonDisabled,
			}})
			got := statusOf(t, td, ctx)
			wantItem(t, "the file", got, 0, false, "upstream")
			wantItem(t, "the git helper", got, 1, true, "")
			wantItem(t, "the agent", got, 2, false, "disabled")
			if n := td.uses.snapshotCalls.count(); n != 1 {
				t.Errorf("Snapshot was called %d times, want once", n)
			}
		})

		t.Run("a row failure before an alias", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil, statusDeliveredRows()...)
			statusUpdateRow(t, td, classFile, statusFilePath, map[string]any{"desired_digest": "", "written_digest": "", "reason": "write-failed"})
			td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{State: credential.UseState{
				Outcome: credential.OutcomeNone, Reason: credential.ReasonUpstream,
			}})
			wantItem(t, "both a row and an alias", statusOf(t, td, ctx), 0, false, "write-failed")
		})

		t.Run("pending", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil, statusDeliveredRows()...)
			statusUpdateRow(t, td, classFile, statusFilePath, map[string]any{"desired_digest": "", "written_digest": ""})
			statusUpdateRow(t, td, classHelper, planAgentPath, map[string]any{"desired_digest": "", "written_digest": ""})
			statusUpdateRow(t, td, classConf, planHelperPath+".conf", map[string]any{"written_digest": "older"})
			td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{State: credential.UseState{Outcome: credential.OutcomeNone}})
			got := statusOf(t, td, ctx)
			wantItem(t, "an alias that gives no reason", got, 0, false, "pending")
			wantItem(t, "a row still to be written", got, 1, false, "pending")
			wantItem(t, "an alias the core does not list", got, 2, false, "pending")
		})

		t.Run("a core that does not know the environment", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil)
			got := statusOf(t, td, ctx)
			for i := range got.Items {
				wantItem(t, "no rows and no use in the core", got, i, false, "pending")
			}
		})

		t.Run("a placeholder row of a deferred helper", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusPlan(), false, nil,
				statusRow(classFile, statusFilePath, ""), statusPlaceholderRow(classHelper, planHelperPath),
				statusRow(classHelper, planAgentPath, ""), statusRow(classConf, planAgentPath+".conf", ""),
				statusRow(classSocket, planAgentPath, planSocket))
			td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{State: credential.UseState{
				Outcome: credential.OutcomeNone, Reason: credential.ReasonUpstream,
			}})
			got := statusOf(t, td, ctx)
			wantItem(t, "the file", got, 0, true, "")
			wantItem(t, "the deferred helper", got, 1, false, "write-failed")
			wantItem(t, "the agent", got, 2, true, "")
			if n := td.uses.snapshotCalls.count(); n != 0 {
				t.Errorf("Snapshot was called %d times for a failure the placeholder row explains, want never", n)
			}
		})

		t.Run("withdrawn", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			p := withItems(statusPlan(), append(statusPlan().Items, envItem("TOKEN", "${tok.token}"), envItem("LIT", "x"))...)
			statusSeed(t, td, p, true, []dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/data", Placed: true}},
				statusDeliveredRows()...)
			got := statusOf(t, td, ctx)
			if len(got.Items) != 5 {
				t.Fatalf("Status gave %d items, want 5", len(got.Items))
			}
			for i := range got.Items {
				wantItem(t, "a withdrawn environment", got, i, false, "withdrawn")
				if got.Items[i].Versions != nil || got.Items[i].ExpiresAt != nil {
					t.Errorf("item %d of a withdrawn environment carries versions or an expiry", i)
				}
			}
			if len(got.Dirs) != 1 || !got.Dirs[0].Placed {
				t.Errorf("dirs = %+v, want the one directory as recorded", got.Dirs)
			}
		})
	})
}

// statusEnvPlan is a plan with the environment variables the status cases of
// them need.
func statusEnvPlan() Plan {
	return withItems(validPlan(),
		envItem("TOKEN", "${tok.token}"),
		envItem("BOTH", "${tok.user}:${free.anything}"),
		envItem("LIT", "plain"),
		envItem("ROOT", "${root}"),
	)
}

// TestStatusEnvItems checks that an environment variable is delivered when
// every field it references can be given now, with the versions and the
// earliest expiry of those values, and otherwise names the reason of the first
// reference that cannot be given.
func TestStatusEnvItems(t *testing.T) {
	soon := time.UnixMilli(2_000_000).UTC()
	later := time.UnixMilli(9_000_000).UTC()
	tok := credential.UseState{Outcome: credential.OutcomeValue, Value: credential.Value{
		Fields: map[string][]byte{"token": []byte(envToken), "user": []byte("u")}, Version: 4, ExpiresAt: &later,
	}}
	free := credential.UseState{Outcome: credential.OutcomeKeep, Value: credential.Value{
		Fields: map[string][]byte{"anything": []byte("x")}, Version: 2, ExpiresAt: &soon,
	}}
	cases := []struct {
		name   string
		states map[string]credential.UseState
		want   []ItemStatus
	}{
		{
			"every value given",
			map[string]credential.UseState{"tok": tok, "free": free},
			[]ItemStatus{
				{Delivered: true, Versions: map[string]int64{"tok": 4}, ExpiresAt: &later},
				{Delivered: true, Versions: map[string]int64{"tok": 4, "free": 2}, ExpiresAt: &soon},
				{Delivered: true},
				{Delivered: true},
			},
		},
		{
			"an alias without a value",
			map[string]credential.UseState{"tok": tok, "free": {Outcome: credential.OutcomeNone, Reason: credential.ReasonUpstream}},
			[]ItemStatus{
				{Delivered: true, Versions: map[string]int64{"tok": 4}, ExpiresAt: &later},
				{Versions: map[string]int64{"tok": 4}, ExpiresAt: &later, Reason: "upstream"},
				{Delivered: true},
				{Delivered: true},
			},
		},
		{
			"a field the value lacks",
			map[string]credential.UseState{
				"tok":  {Outcome: credential.OutcomeValue, Value: credential.Value{Fields: map[string][]byte{"token": []byte("t")}, Version: 4}},
				"free": free,
			},
			[]ItemStatus{
				{Delivered: true, Versions: map[string]int64{"tok": 4}},
				{Versions: map[string]int64{"tok": 4, "free": 2}, ExpiresAt: &soon, Reason: "missing-field"},
				{Delivered: true},
				{Delivered: true},
			},
		},
		{
			"an alias without a reason and one the core does not list",
			map[string]credential.UseState{"free": {Outcome: credential.OutcomeNone}},
			[]ItemStatus{{Reason: "pending"}, {Reason: "pending"}, {Delivered: true}, {Delivered: true}},
		},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				td, ctx := applyDeliveries(t, e)
				statusSeed(t, td, statusEnvPlan(), false, nil)
				for alias, state := range c.states {
					td.uses.setAlias(applyTenant, applyEnv, alias, fakeAlias{State: state})
				}
				got := statusOf(t, td, ctx)
				if len(got.Items) != len(c.want) {
					t.Fatalf("Status gave %d items, want %d", len(got.Items), len(c.want))
				}
				for i, want := range c.want {
					want.Item = statusEnvPlan().Items[i]
					if !reflect.DeepEqual(got.Items[i], want) {
						t.Errorf("item %d = %+v, want %+v", i, got.Items[i], want)
					}
				}
				if n := td.uses.snapshotCalls.count(); n != 1 {
					t.Errorf("Snapshot was called %d times, want once", n)
				}
			})
		}

		t.Run("a core that does not know the environment", func(t *testing.T) {
			td, ctx := applyDeliveries(t, e)
			statusSeed(t, td, statusEnvPlan(), false, nil)
			got := statusOf(t, td, ctx)
			wantItem(t, "TOKEN", got, 0, false, "pending")
			wantItem(t, "BOTH", got, 1, false, "pending")
			wantItem(t, "LIT", got, 2, true, "")
			wantItem(t, "ROOT", got, 3, true, "")
		})
	})
}

// TestStatusDirs checks the directories of the status: Lost and Placed as
// recorded, and the reason taken from the record, else from the core.
func TestStatusDirs(t *testing.T) {
	dirs := []dirRecord{
		{Alias: "dir", Credential: planDirID, Target: "/mnt/a", Placed: true},
		{Alias: "dir2", Credential: planDirID, Target: "/mnt/b", Reason: "place-failed"},
		{Alias: "dir3", Credential: planDirID, Target: "/mnt/c", Deleted: true},
	}
	want := []DirStatus{
		{Mount: DirMount{Alias: "dir", Target: "/mnt/a"}, Placed: true, Reason: "disabled"},
		{Mount: DirMount{Alias: "dir2", Target: "/mnt/b"}, Reason: "place-failed"},
		{Mount: DirMount{Alias: "dir3", Target: "/mnt/c"}, Lost: true, Reason: "deleted"},
	}
	plan := withItems(validPlan())
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		statusSeed(t, td, plan, false, dirs)
		td.uses.setAlias(applyTenant, applyEnv, "dir", fakeAlias{State: credential.UseState{
			Outcome: credential.OutcomeDirectory, Reason: credential.ReasonDisabled,
		}})
		td.uses.setAlias(applyTenant, applyEnv, "dir2", fakeAlias{State: credential.UseState{
			Outcome: credential.OutcomeDirectory, Reason: credential.ReasonDisabled,
		}})
		td.uses.setAlias(applyTenant, applyEnv, "dir3", fakeAlias{State: credential.UseState{
			Outcome: credential.OutcomeNone, Reason: credential.ReasonDeleted,
		}})
		got := statusOf(t, td, ctx)
		if !reflect.DeepEqual(got.Dirs, want) || len(got.Items) != 0 {
			t.Errorf("Status = %+v, want no items and the dirs %+v", got, want)
		}
		if n := td.uses.snapshotCalls.count(); n != 1 {
			t.Errorf("Snapshot was called %d times, want once", n)
		}
	})

	td, ctx := applyDeliveries(t, engines[0])
	statusSeed(t, td, plan, false, dirs)
	got := statusOf(t, td, ctx)
	wantNoSnapshot := []DirStatus{
		{Mount: DirMount{Alias: "dir", Target: "/mnt/a"}, Placed: true},
		{Mount: DirMount{Alias: "dir2", Target: "/mnt/b"}, Reason: "place-failed"},
		{Mount: DirMount{Alias: "dir3", Target: "/mnt/c"}, Lost: true},
	}
	if !reflect.DeepEqual(got.Dirs, wantNoSnapshot) {
		t.Errorf("dirs of a core that does not know the environment = %+v, want %+v", got.Dirs, wantNoSnapshot)
	}
}

// TestStatusNoPlan checks that an environment with no plan, a plan row that
// never held one, or a context without a tenant answers ErrNotFound and
// reaches neither the core nor the lease.
func TestStatusNoPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		if _, err := td.d.Status(ctx, applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Status with no row: err = %v, want ErrNotFound", err)
		}
		if err := td.database.session(t).Create(&planRow{TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID}).Error; err != nil {
			t.Fatalf("seeding an empty plan row: %v", err)
		}
		if _, err := td.d.Status(ctx, applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Status with a row that never held a plan: err = %v, want ErrNotFound", err)
		}
		if _, err := td.d.Status(t.Context(), applyEnv); !errors.Is(err, ErrNotFound) {
			t.Errorf("Status without a tenant: err = %v, want ErrNotFound", err)
		}
		if _, err := td.d.Status(ctx, Environment{Kind: "nowhere", ID: applyEnv.ID}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Status of an unregistered kind: err = %v, want ErrUnsupported", err)
		}
		if s, a := td.uses.snapshotCalls.count(), td.leases.acquireCalls.count(); s != 0 || a != 0 {
			t.Errorf("Snapshot was called %d times and the lease taken %d, want neither", s, a)
		}
	})
}

// TestStatusSnapshotOnlyWhenNeeded checks that Status asks the core for a
// snapshot at most once and only when an item that is not delivered or an
// environment variable or a directory needs it, that a core that does not know
// the environment is no error, and that Status changes nothing.
func TestStatusSnapshotOnlyWhenNeeded(t *testing.T) {
	undeliver := func(class, rowPath string, columns map[string]any) func(*testing.T, *testDeliveries) {
		return func(t *testing.T, td *testDeliveries) { statusUpdateRow(t, td, class, rowPath, columns) }
	}
	dirs := []dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/a", Placed: true}}
	cases := []struct {
		name      string
		plan      Plan
		withdrawn bool
		dirs      []dirRecord
		change    func(*testing.T, *testDeliveries)
		want      int
	}{
		{"delivered files and helpers", statusPlan(), false, nil, nil, 0},
		{"a variable without a reference", withItems(validPlan(), envItem("A", "x"), envItem("B", "${root}")), false, nil, nil, 0},
		{"two variables with references", statusEnvPlan(), false, nil, nil, 1},
		{
			"a failure a row explains", statusPlan(), false, nil,
			undeliver(classFile, statusFilePath, map[string]any{"written_digest": "", "reason": "write-failed"}), 0,
		},
		{
			"a row still to be written", statusPlan(), false, nil,
			undeliver(classFile, statusFilePath, map[string]any{"written_digest": "old"}), 0,
		},
		{"two items without a value", statusPlan(), false, nil, func(t *testing.T, td *testDeliveries) {
			undeliver(classFile, statusFilePath, map[string]any{"desired_digest": "", "written_digest": ""})(t, td)
			undeliver(classHelper, planAgentPath, map[string]any{"desired_digest": "", "written_digest": ""})(t, td)
		}, 1},
		{"directories", withItems(validPlan()), false, dirs, nil, 1},
		{"a withdrawn environment", withItems(statusPlan(), envItem("A", "${tok.token}")), true, nil, nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			td, ctx := applyDeliveries(t, engines[0])
			statusSeed(t, td, c.plan, c.withdrawn, c.dirs, statusDeliveredRows()...)
			if c.change != nil {
				c.change(t, td)
			}
			rowBefore, _ := applyRow(t, td, applyEnv)
			rowsBefore := statusRowsOf(t, td)
			statusOf(t, td, ctx)
			if n := td.uses.snapshotCalls.count(); n != c.want {
				t.Errorf("Snapshot was called %d times, want %d", n, c.want)
			}
			if rowAfter, _ := applyRow(t, td, applyEnv); !reflect.DeepEqual(rowAfter, rowBefore) || !reflect.DeepEqual(statusRowsOf(t, td), rowsBefore) {
				t.Error("Status changed a row")
			}
			if h, r, a := td.uses.holdCalls.count(), td.uses.refreshCalls.count(), td.leases.acquireCalls.count(); h+r+a != 0 {
				t.Errorf("Status called Hold %d times, Refresh %d and took the lease %d, want none", h, r, a)
			}
		})
	}

	t.Run("an error of the core", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		statusSeed(t, td, statusEnvPlan(), false, nil)
		td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{}, errFake
		}
		if _, err := td.d.Status(ctx, applyEnv); !errors.Is(err, errFake) {
			t.Errorf("Status when Snapshot fails: err = %v, want the failure", err)
		}
	})
}
