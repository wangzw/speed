package delivery

import (
	"io/fs"
	"maps"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// desiredOne runs desiredFiles over p and s with the fake carrier's root and
// address and returns its only row.
func desiredOne(t *testing.T, p Plan, s credential.Snapshot) desiredRow {
	t.Helper()
	rows, err := desiredFiles(p, s, renderScope{
		root:   fakeCarrierRoot,
		socket: func(string) (string, error) { return fakeCarrierAddress, nil },
	})
	if err != nil {
		t.Fatalf("desiredFiles = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("desiredFiles returned %d rows, want 1", len(rows))
	}
	return rows[0]
}

// snapshotOf builds a snapshot from alias states.
func snapshotOf(states map[string]credential.UseState) credential.Snapshot {
	return credential.Snapshot{Sequence: 1, Uses: states}
}

// TestDesiredFileRendered checks that a file whose aliases all have values is
// rendered and inserted with the digest of its content and mode, and carries
// the versions of its values and their earliest expiry.
func TestDesiredFileRendered(t *testing.T) {
	early, late := testEpoch.Add(time.Hour), testEpoch.Add(2*time.Hour)
	const value = "user=${gh.user} token=${gh.token} key=${aws.key}"
	const want = "user=octo token=s3cr3t key=AKIA"
	plan := filePlan("/home/a/token", value, 0o640)
	states := map[string]credential.UseState{
		"gh":  {Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"user": "octo", "token": "s3cr3t"}, 3, &late)},
		"aws": {Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"key": "AKIA"}, 5, &early)},
	}

	row := desiredOne(t, plan, snapshotOf(states))
	if string(row.content) != want || row.mode != 0o640 || row.keep || row.reason != "" {
		t.Errorf("desired row = %+v, want content %q, mode 0640, no keep, no reason", row, want)
	}
	if row.digest != contentDigest(0o640, []byte(want)) {
		t.Errorf("digest = %q, want the digest of the content and mode", row.digest)
	}
	if !maps.Equal(row.versions, map[string]int64{"gh": 3, "aws": 5}) {
		t.Errorf("versions = %v, want gh 3 and aws 5", row.versions)
	}
	if row.expiresAt == nil || *row.expiresAt != early.UnixMilli() {
		t.Errorf("expiresAt = %v, want the earlier expiry %d", row.expiresAt, early.UnixMilli())
	}

	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.stopAtWrites()
		for alias, state := range states {
			f.setState(alias, state)
		}
		f.seedPlan(t, plan, nil, nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		got := f.fileRow(t, "/home/a/token")
		if got.DesiredDigest != row.digest || got.WrittenDigest != "" || got.Uncertain || got.Writing {
			t.Errorf("file row = %+v, want the desired digest and nothing written", got)
		}
	})
}

// TestDesiredFileMissingAliasRemoves checks that a file one of whose aliases
// has no value should not exist: its row takes the empty digest and the
// alias's reason, and no row is inserted for it. Once the alias has a value
// again the row takes the rendered digest and loses the reason.
func TestDesiredFileMissingAliasRemoves(t *testing.T) {
	plan := filePlan("/f", "${gh.token}:${aws.key}", 0)
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("alias without value", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.stopAtWrites()
			f.setValue("aws", map[string]string{"key": "k"}, 1, nil)
			f.setState("gh", credential.UseState{Outcome: credential.OutcomeNone, Reason: credential.ReasonUpstream})
			f.seedPlan(t, plan, nil, nil)
			f.seedRow(t, classFile, "/f", "old", "old", false)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.fileRow(t, "/f"); row.DesiredDigest != "" || row.Reason != string(credential.ReasonUpstream) ||
				row.WrittenDigest != "old" {
				t.Errorf("file row = %+v, want an empty desired digest with reason upstream", row)
			}
		})
		t.Run("alias absent from the snapshot", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.stopAtWrites()
			f.setValue("aws", map[string]string{"key": "k"}, 1, nil)
			f.seedPlan(t, plan, nil, nil)
			f.seedRow(t, classFile, "/f", "old", "old", false)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.fileRow(t, "/f"); row.DesiredDigest != "" {
				t.Errorf("file row = %+v, want an empty desired digest", row)
			}
		})
		t.Run("value returns", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.stopAtWrites()
			f.setValue("aws", map[string]string{"key": "k"}, 1, nil)
			f.setState("gh", noValueState(credential.ReasonDisabled))
			f.seedPlan(t, plan, nil, nil)
			f.seedRow(t, classFile, "/f", "old", "old", false)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.fileRow(t, "/f"); row.Reason != string(credential.ReasonDisabled) {
				t.Fatalf("file row = %+v, want reason disabled while gh has no value", row)
			}
			f.setValue("gh", map[string]string{"token": "t"}, 1, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if row := f.fileRow(t, "/f"); row.DesiredDigest != fileDigest("t:k") || row.Reason != "" {
				t.Errorf("file row = %+v, want the rendered digest and no reason once gh has a value", row)
			}
		})
		t.Run("no row", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.setState("gh", credential.UseState{Outcome: credential.OutcomeNone, Reason: credential.ReasonPending})
			f.seedPlan(t, plan, nil, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if rows := f.rows(t, tablesTestTenant, convergeEnv); len(rows) != 0 {
				t.Errorf("rows = %+v, want none for a file that should not exist", rows)
			}
		})
	})
}

// keepState is a keep outcome whose current value has token t.
func keepState(token string) credential.UseState {
	return credential.UseState{Outcome: credential.OutcomeKeep, Value: convergeValue(map[string]string{"token": token}, 2, nil)}
}

// TestDesiredFileKeepsCurrentRow checks that a file one of whose aliases keeps
// its value leaves a certain row as it is.
func TestDesiredFileKeepsCurrentRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.setState("gh", keepState("kept"))
		f.setValue("aws", map[string]string{"key": "k"}, 1, nil)
		f.seedPlan(t, filePlan("/f", "${gh.token}${aws.key}", 0), nil, nil)
		before := f.seedRow(t, classFile, "/f", "old", "old", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if row := f.fileRow(t, "/f"); row != before {
			t.Errorf("file row = %+v, want it unchanged: %+v", row, before)
		}
	})
}

// TestDesiredFileKeepRerendersUncertainRow checks that a kept file whose row
// is uncertain is rendered again from the current values.
func TestDesiredFileKeepRerendersUncertainRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.stopAtWrites()
		f.setState("gh", keepState("kept"))
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, nil)
		f.seedRow(t, classFile, "/f", "old", "old", true)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if row := f.fileRow(t, "/f"); row.DesiredDigest != contentDigest(defaultFileMode, []byte("kept")) || !row.Uncertain {
			t.Errorf("file row = %+v, want the digest of the kept value and the row still uncertain", row)
		}
	})
}

// TestDesiredFileKeepWithoutRowWaits checks that a kept file without a row is
// not inserted.
func TestDesiredFileKeepWithoutRowWaits(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.setState("gh", keepState("kept"))
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0), nil, nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if rows := f.rows(t, tablesTestTenant, convergeEnv); len(rows) != 0 {
			t.Errorf("rows = %+v, want none while the value is kept", rows)
		}
	})
}

// TestDesiredFileMissingField checks that a template referencing a field the
// value lacks makes the file one that should not exist, with reason
// missing-field.
func TestDesiredFileMissingField(t *testing.T) {
	plan := filePlan("/f", "${gh.password}", 0)
	states := map[string]credential.UseState{
		"gh": {Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"token": "t"}, 1, nil)},
	}
	if row := desiredOne(t, plan, snapshotOf(states)); row.digest != "" || row.reason != string(credential.ReasonMissingField) {
		t.Errorf("desired row = %+v, want no digest and reason missing-field", row)
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.stopAtWrites()
		f.setState("gh", states["gh"])
		f.seedPlan(t, plan, nil, nil)
		f.seedRow(t, classFile, "/f", "old", "old", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if row := f.fileRow(t, "/f"); row.DesiredDigest != "" || row.Reason != string(credential.ReasonMissingField) {
			t.Errorf("file row = %+v, want an empty desired digest with reason missing-field", row)
		}
	})
}

// TestDesiredRootAndSocketRendering checks that ${root} renders the root Stat
// reports and ${socket(…)} the address SocketAddress answers for the helper
// item at that path.
func TestDesiredRootAndSocketRendering(t *testing.T) {
	agent := HelperTarget{
		Path: "/usr/local/bin/agent", Protocol: protocolSSHAgent, Socket: "/run/agent.sock",
		Routes: []Route{{Slots: map[string]string{"key": "${gh.key}"}}},
	}
	plan := Plan{Items: []Item{
		{File: &FileTarget{Path: "/f"}, Value: "root=${root} sock=${socket(/usr/local/bin/agent)}"},
		{Helper: &agent},
	}}
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.carrier.Info.Root = "/srv/env-root"
		f.td.carrier.Address = "/srv/env-root/run/agent.sock"
		f.seedPlan(t, plan, nil, nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		want := "root=/srv/env-root sock=/srv/env-root/run/agent.sock"
		if row := f.fileRow(t, "/f"); row.DesiredDigest != contentDigest(defaultFileMode, []byte(want)) {
			t.Errorf("file row's desired digest = %q, want the digest of %q", row.DesiredDigest, want)
		}
		calls := f.td.carrier.socketAddressCalls.all()
		if len(calls) != 1 || calls[0].ID != convergeEnv.ID || calls[0].Helper.Path != agent.Path ||
			calls[0].Helper.Socket != agent.Socket || calls[0].Helper.Protocol != agent.Protocol {
			t.Errorf("SocketAddress calls = %+v, want one for the agent helper item", calls)
		}
	})
}

// TestDesiredFileModeDefault checks that a zero mode is written as 0600 and
// that the mode enters the digest.
func TestDesiredFileModeDefault(t *testing.T) {
	row := desiredOne(t, filePlan("/f", "plain", 0), snapshotOf(nil))
	if row.mode != fs.FileMode(0o600) || row.digest != contentDigest(0o600, []byte("plain")) {
		t.Errorf("desired row = %+v, want mode 0600 and its digest", row)
	}
	if contentDigest(0o600, []byte("plain")) == contentDigest(0o644, []byte("plain")) {
		t.Error("the digest does not depend on the mode")
	}
}

// TestDesiredRowsFollowPlan checks that the rows follow the plan: a rendered
// file's row takes the new digest, the row of a file the plan no longer has
// takes the empty digest, and rows of other environments and tenants are
// untouched.
func TestDesiredRowsFollowPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.stopAtWrites()
		f.setValue("gh", map[string]string{"token": "new"}, 2, nil)
		f.seedPlan(t, filePlan("/a", "${gh.token}", 0), nil, nil)
		f.seedRow(t, classFile, "/a", "old-a", "old-a", false)
		f.seedRow(t, classFile, "/b", "old-b", "old-b", false)
		other := credential.Holder{Kind: convergeEnv.Kind, ID: "env-2"}
		otherRow := tablesBareDeliveryRow(tablesTestTenant, other.Kind, other.ID, classFile, "/b")
		otherRow.DesiredDigest = "keep-me"
		tablesMustCreate(t, f.td.database, "the other environment's row", &otherRow)
		foreign := tablesBareDeliveryRow(tablesOtherTenant, convergeEnv.Kind, convergeEnv.ID, classFile, "/b")
		foreign.DesiredDigest = "keep-me"
		tablesMustCreate(t, f.td.database, "the other tenant's row", &foreign)

		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		rows := f.rows(t, tablesTestTenant, convergeEnv)
		if got := rows[rowKey{classFile, "/a"}]; got.DesiredDigest != contentDigest(defaultFileMode, []byte("new")) ||
			got.WrittenDigest != "old-a" {
			t.Errorf("row /a = %+v, want the new desired digest and the old written one", got)
		}
		if got := rows[rowKey{classFile, "/b"}]; got.DesiredDigest != "" || got.WrittenDigest != "old-b" {
			t.Errorf("row /b = %+v, want an empty desired digest", got)
		}
		if got := f.rows(t, tablesTestTenant, other)[rowKey{classFile, "/b"}]; got.DesiredDigest != "keep-me" {
			t.Errorf("the other environment's row = %+v, want it untouched", got)
		}
		if got := f.rows(t, tablesOtherTenant, convergeEnv)[rowKey{classFile, "/b"}]; got.DesiredDigest != "keep-me" {
			t.Errorf("the other tenant's row = %+v, want it untouched", got)
		}
	})
}
