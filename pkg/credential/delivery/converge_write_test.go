package delivery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// tokenValue sets the token field of alias gh to s for convergeEnv.
func (f *convergeFixture) tokenValue(s string) {
	f.setValue("gh", map[string]string{"token": s}, 1, nil)
}

// TestWriteRowsOnlyWhenChanged checks that only a row whose desired digest
// differs from the written one reaches the carrier.
func TestWriteRowsOnlyWhenChanged(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/changed", "/same"), nil, nil)
		f.seedRow(t, classFile, "/same", fileDigest("t"), fileDigest("t"), false)
		f.seedRow(t, classFile, "/changed", "old", "old", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/changed"}) {
			t.Errorf("WriteFile paths = %v, want only /changed", got)
		}
		if row := f.fileRow(t, "/changed"); row.WrittenDigest != fileDigest("t") {
			t.Errorf("row /changed = %+v, want the new content written", row)
		}
	})
}

// TestWriteMarksWritingBeforeCall checks that a row is marked as being written,
// and that mark committed, before the carrier is called, and cleared after.
func TestWriteMarksWritingBeforeCall(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		f.seedRow(t, classFile, "/f", "old", "old", false)
		var seen []bool
		f.td.carrier.writeFileFn = func(_ context.Context, _ string, path string, _ fs.FileMode, _ []byte) error {
			seen = append(seen, f.fileRow(t, path).Writing)
			return nil
		}
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if !slices.Equal(seen, []bool{true}) {
			t.Errorf("writing as read during the call = %v, want [true]", seen)
		}
		if row := f.fileRow(t, "/f"); row.Writing {
			t.Errorf("row = %+v, still being written after the call", row)
		}
	})
}

// TestWriteRecordsDeliveredRow checks what a successful write records: the
// written digest, the versions and expiry of the values, a certain row without
// a reason or a reported failure, and the call itself.
func TestWriteRecordsDeliveredRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		expires := testEpoch.Add(time.Hour)
		f.setValue("gh", map[string]string{"token": "t"}, 3, &expires)
		f.seedPlan(t, filePlan("/f", "${gh.token}", 0o640), nil, nil)
		f.seedRow(t, classFile, "/f", "old", "old", false)
		f.setRow(t, classFile, "/f", map[string]any{"reason": reasonWriteFailed, "failure_notified": true})
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		calls := f.td.carrier.writeFileCalls.all()
		if len(calls) != 1 || calls[0].ID != convergeEnv.ID || calls[0].Path != "/f" || calls[0].Mode != 0o640 ||
			string(calls[0].Content) != "t" {
			t.Errorf("WriteFile calls = %+v, want one writing t at /f with mode 0640", calls)
		}
		row := f.fileRow(t, "/f")
		want := contentDigest(0o640, []byte("t"))
		if row.DesiredDigest != want || row.WrittenDigest != want || row.Writing || row.Uncertain ||
			row.Reason != "" || row.FailureNotified {
			t.Errorf("row = %+v, want the digest %q written, certain, without a reason or a reported failure", row, want)
		}
		if row.ExpiresAt == nil || *row.ExpiresAt != expires.UnixMilli() {
			t.Errorf("expires_at = %v, want %d", row.ExpiresAt, expires.UnixMilli())
		}
		if versions, err := decodeVersions("row", row.Versions); err != nil || !maps.Equal(versions, map[string]int64{"gh": 3}) {
			t.Errorf("versions = %v (%v), want gh 3", versions, err)
		}
	})
}

// TestWriteRemovesAndDeletesRows checks that a row that should no longer exist
// is removed from the environment and deleted, and that a row that holds
// nothing and is certain is deleted without a carrier call.
func TestWriteRemovesAndDeletesRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.seedPlan(t, filePlan("/kept", "plain", 0), nil, nil)
		f.seedRow(t, classFile, "/kept", fileDigest("plain"), fileDigest("plain"), false)
		f.seedRow(t, classFile, "/gone", "x", "x", false)
		f.seedRow(t, classFile, "/empty", "", "", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if got := f.removedPaths(); !slices.Equal(got, []string{"/gone"}) {
			t.Errorf("RemoveFile paths = %v, want only /gone", got)
		}
		if got := f.writtenPaths(); len(got) != 0 {
			t.Errorf("WriteFile paths = %v, want none", got)
		}
		rows := f.rows(t, tablesTestTenant, convergeEnv)
		if _, ok := rows[rowKey{classFile, "/kept"}]; !ok || len(rows) != 1 {
			t.Errorf("rows = %v, want only /kept", rows)
		}
	})
}

// TestWriteRemovesHelperBeforeConf checks that when a helper item leaves the
// plan its helper program is removed before its conf file.
func TestWriteRemovesHelperBeforeConf(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		f.seedPlan(t, filePlan("/f", "plain", 0), nil, nil)
		f.seedRow(t, classFile, "/f", fileDigest("plain"), fileDigest("plain"), false)
		f.seedRow(t, classHelper, helperPath, "old", "old", false)
		f.seedRow(t, classConf, confPath, "old", "old", false)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if got, want := f.removedPaths(), []string{helperPath, confPath}; !slices.Equal(got, want) {
			t.Errorf("RemoveFile paths = %v, want %v", got, want)
		}
	})
}

// TestWriteKeepsConfWhileHelperStays checks that the conf file of a helper
// program the carrier cannot remove stays for the next convergence, and that
// the failure is answered.
func TestWriteKeepsConfWhileHelperStays(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newHelperFixture(t, e)
		f.seedPlan(t, filePlan("/f", "plain", 0), nil, nil)
		f.seedRow(t, classFile, "/f", fileDigest("plain"), fileDigest("plain"), false)
		f.seedRow(t, classHelper, helperPath, "old", "old", false)
		f.seedRow(t, classConf, confPath, "old", "old", false)
		f.td.carrier.removeFileFn = func(_ context.Context, _, p string) error {
			if p == helperPath {
				return errDiskFull
			}
			return nil
		}
		f.td.expectLogs(t, writeFailedLog(helperPath, errDiskFull, "RemoveFile of the helper program answers disk full"))
		if err := f.converge(true); !errors.Is(err, errDiskFull) {
			t.Fatalf("converge = %v, want the removal failure", err)
		}
		if got, want := f.removedPaths(), []string{helperPath}; !slices.Equal(got, want) {
			t.Errorf("RemoveFile paths = %v, want only %v", got, want)
		}
		if _, ok := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classConf, confPath}]; !ok {
			t.Error("the conf row is gone while its helper program stays")
		}
	})
}

// TestWriteUncertainRowsAreRedone checks that an uncertain row, or one left
// being written, is written again although its digests agree, and that one that
// should not exist is removed before it is deleted.
func TestWriteUncertainRowsAreRedone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		plan := Plan{Items: []Item{
			{File: &FileTarget{Path: "/same"}, Value: "plain"},
			{File: &FileTarget{Path: "/writing"}, Value: "plain"},
		}}
		f.seedPlan(t, plan, nil, nil)
		f.seedRow(t, classFile, "/same", fileDigest("plain"), fileDigest("plain"), true)
		f.seedRow(t, classFile, "/writing", fileDigest("plain"), fileDigest("plain"), false)
		f.setRow(t, classFile, "/writing", map[string]any{"writing": true})
		f.seedRow(t, classFile, "/never", "x", "", true)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/same", "/writing"}) {
			t.Errorf("WriteFile paths = %v, want /same and /writing", got)
		}
		if got := f.removedPaths(); !slices.Equal(got, []string{"/never"}) {
			t.Errorf("RemoveFile paths = %v, want /never", got)
		}
		rows := f.rows(t, tablesTestTenant, convergeEnv)
		for _, path := range []string{"/same", "/writing"} {
			if row := rows[rowKey{classFile, path}]; row.Uncertain || row.Writing {
				t.Errorf("row %s = %+v, want it certain and not being written", path, row)
			}
		}
		if _, ok := rows[rowKey{classFile, "/never"}]; ok {
			t.Error("the row /never is still there")
		}
	})
}

// TestWriteSocketRows checks that a signing socket row is placed with the whole
// helper item and removed with the path and socket it records, never through
// WriteFile or RemoveFile.
func TestWriteSocketRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("placed", func(t *testing.T) {
			f := newHelperFixture(t, e)
			agent := helperTargetOf(protocolSSHAgent, helperPath, "gh")
			f.seedPlan(t, helperPlan(agent), nil, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			calls := f.td.carrier.placeSocketCalls.all()
			if len(calls) != 1 || calls[0].ID != convergeEnv.ID || !reflect.DeepEqual(calls[0].Helper, agent) {
				t.Errorf("PlaceSocket calls = %+v, want one with the helper item %+v", calls, agent)
			}
			if got := f.writtenPaths(); !slices.Equal(got, []string{confPath, helperPath}) {
				t.Errorf("WriteFile paths = %v, want the conf file and the program only", got)
			}
			if row := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classSocket, helperPath}]; row.WrittenDigest == "" ||
				row.WrittenDigest != row.DesiredDigest {
				t.Errorf("socket row = %+v, want it written", row)
			}
		})
		t.Run("removed", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.seedPlan(t, filePlan("/f", "plain", 0), nil, nil)
			f.seedSocketRow(t, helperPath, "/run/old.sock", "x", "x")
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			calls := f.td.carrier.removeSocketCalls.all()
			want := HelperTarget{Path: helperPath, Socket: "/run/old.sock"}
			if len(calls) != 1 || calls[0].ID != convergeEnv.ID || !reflect.DeepEqual(calls[0].Helper, want) {
				t.Errorf("RemoveSocket calls = %+v, want one with %+v", calls, want)
			}
			if got := f.removedPaths(); len(got) != 0 {
				t.Errorf("RemoveFile paths = %v, want none", got)
			}
			if _, ok := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classSocket, helperPath}]; ok {
				t.Error("the socket row is still there")
			}
		})
	})
}

// TestWriteSocketMoveRemovesOldFirst checks that when a helper item listens at
// another socket than its row records, the carrier is told to remove the old
// location before it places the new one, and that the row records the new
// location only once it is placed, so that a convergence that stops half way
// can still remove the old one.
func TestWriteSocketMoveRemovesOldFirst(t *testing.T) {
	const oldSocket, newSocket = "/run/old.sock", "/run/new.sock"
	moved := helperTargetOf(protocolSSHAgent, helperPath, "gh")
	moved.Socket = newSocket
	oldDigest := socketDigest(helperPath, oldSocket)
	newDigest := socketDigest(helperPath, newSocket)
	seed := func(t *testing.T, e engine) *convergeFixture {
		f := newHelperFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, helperPlan(moved), nil, nil)
		f.seedSocketRow(t, helperPath, oldSocket, oldDigest, oldDigest)
		return f
	}
	// trace makes the carrier answer removeErr and placeErr and returns the
	// socket calls it receives, in order.
	trace := func(f *convergeFixture, removeErr, placeErr error) *[]string {
		var order []string
		f.td.carrier.removeSocketFn = func(_ context.Context, _ string, h HelperTarget) error {
			order = append(order, "remove "+h.Path+" "+h.Socket)
			return removeErr
		}
		f.td.carrier.placeSocketFn = func(_ context.Context, _ string, h HelperTarget) error {
			order = append(order, "place "+h.Path+" "+h.Socket)
			return placeErr
		}
		return &order
	}
	socketRow := func(t *testing.T, f *convergeFixture) deliveryRow {
		t.Helper()
		return f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classSocket, helperPath}]
	}
	removeOld := "remove " + helperPath + " " + oldSocket
	placeNew := "place " + helperPath + " " + newSocket
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("the old location goes before the new one is placed", func(t *testing.T) {
			f := seed(t, e)
			order := trace(f, nil, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			if want := []string{removeOld, placeNew}; !slices.Equal(*order, want) {
				t.Errorf("socket calls = %q, want %q", *order, want)
			}
			if row := socketRow(t, f); row.Socket != newSocket || row.WrittenDigest != newDigest || row.DesiredDigest != newDigest {
				t.Errorf("socket row = %+v, want the new location placed and recorded", row)
			}
		})
		for name, c := range map[string]struct {
			removeErr error
			logs      []logExpect
		}{
			"busy":        {removeErr: fmt.Errorf("%w: the socket directory is in use", ErrBusy)},
			"not running": {removeErr: fmt.Errorf("%w: stopped", ErrNotRunning)},
			"other": {removeErr: errDiskFull, logs: []logExpect{
				writeFailedLog(helperPath, errDiskFull, "RemoveSocket of the old location answers disk full"),
			}},
		} {
			t.Run("removing the old location fails: "+name, func(t *testing.T) {
				f := seed(t, e)
				f.td.expectLogs(t, c.logs...)
				order := trace(f, c.removeErr, nil)
				_ = f.converge(true)
				if want := []string{removeOld}; !slices.Equal(*order, want) {
					t.Errorf("socket calls = %q, want only %q", *order, want)
				}
				if row := socketRow(t, f); row.Socket != oldSocket || row.WrittenDigest != oldDigest {
					t.Errorf("socket row = %+v, want it to record the old location still", row)
				}
			})
		}
		t.Run("placing fails after the old location went", func(t *testing.T) {
			f := seed(t, e)
			order := trace(f, nil, errDiskFull)
			f.td.expectLogs(t, writeFailedLog(helperPath, errDiskFull, "PlaceSocket of the new location answers disk full"))
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the placing failure", err)
			}
			if row := socketRow(t, f); row.Socket != oldSocket || row.WrittenDigest != oldDigest {
				t.Errorf("socket row = %+v, want it to record the old location still", row)
			}
			*order = nil
			order = trace(f, nil, nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("second converge = %v", err)
			}
			if want := []string{removeOld, placeNew}; !slices.Equal(*order, want) {
				t.Errorf("socket calls of the second convergence = %q, want %q", *order, want)
			}
			if row := socketRow(t, f); row.Socket != newSocket || row.WrittenDigest != newDigest {
				t.Errorf("socket row = %+v, want the new location placed", row)
			}
		})
	})
}

// TestWriteTimeoutLeavesRowUncertain checks that a call cut short by
// write-timeout leaves its row being written, that the next rows are still
// written, and that the convergence is not complete.
func TestWriteTimeoutLeavesRowUncertain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/a-slow", "/b-fast"), nil, nil)
		entered := make(chan struct{}, 1)
		f.td.carrier.writeFileFn = func(ctx context.Context, _ string, path string, _ fs.FileMode, _ []byte) error {
			if path != "/a-slow" {
				return nil
			}
			entered <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
		f.td.expectLogs(t, writeFailedLog("/a-slow", context.DeadlineExceeded, "WriteFile of /a-slow outlasts write-timeout"))
		done := make(chan error, 1)
		go func() { done <- f.converge(true) }()
		queueReceive(t, entered, "the slow write")
		f.td.manual.Advance(f.td.tunables.WriteTimeout)
		if err := queueReceive(t, done, "the convergence"); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if row := f.fileRow(t, "/a-slow"); !row.Writing || row.WrittenDigest != "" {
			t.Errorf("row /a-slow = %+v, want it still being written with nothing written", row)
		}
		if row := f.fileRow(t, "/b-fast"); row.WrittenDigest != fileDigest("t") {
			t.Errorf("row /b-fast = %+v, want it written", row)
		}
		if row := f.planRow(t); row.Converged != nil {
			t.Errorf("converged = %d, want NULL", *row.Converged)
		}
	})
}

// TestWriteTimeoutFollowsSetting checks that each carrier call reads
// write-timeout anew.
func TestWriteTimeoutFollowsSetting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		calls := make(chan context.Context)
		f.td.carrier.writeFileFn = func(ctx context.Context, _ string, _ string, _ fs.FileMode, _ []byte) error {
			calls <- ctx
			<-ctx.Done()
			return ctx.Err()
		}
		f.td.expectLogs(t, writeFailedLog("/f", context.DeadlineExceeded, "each WriteFile of /f outlasts write-timeout"))
		// Each convergence's call is cut short, so the next one writes again.
		for _, limit := range []time.Duration{20 * time.Second, 3 * time.Second} {
			f.td.tunables.WriteTimeout = limit
			done := make(chan error, 1)
			go func() { done <- f.converge(true) }()
			call := queueReceive(t, calls, "the write")
			f.td.manual.Advance(limit - time.Second)
			if call.Err() != nil {
				t.Errorf("the call ended a second before write-timeout %v", limit)
			}
			f.td.manual.Advance(time.Second)
			queueReceive(t, call.Done(), "the call to end at write-timeout")
			if err := queueReceive(t, done, "the convergence"); err != nil {
				t.Fatalf("converge = %v", err)
			}
		}
		if n := f.td.carrier.writeFileCalls.count(); n != 2 {
			t.Errorf("WriteFile was called %d times, want twice", n)
		}
	})
}

// seedStopCase seeds a convergence whose first write, of /a, answers err, with
// the file /b and a directory left to do after it.
func (f *convergeFixture) seedStopCase(t *testing.T, err error) {
	t.Helper()
	f.tokenValue("t")
	f.td.uses.directoryFn = func(context.Context, credential.Holder, string) (credential.DirRef, error) {
		return credential.DirRef{Credential: "c1", Path: "/srv/dirs/c1"}, nil
	}
	f.seedPlan(t, filesPlan("/a", "/b"), []dirRecord{{Alias: "open", Credential: "c1", Target: "/home/a/open"}}, nil)
	f.failWrites(err, "/a")
}

// expectStopped fails the case unless the convergence stopped at /a without a
// failure: /b and the directory were not tried, /a holds nothing, is not being
// written and has no reason, and converged is not written.
func (f *convergeFixture) expectStopped(t *testing.T) {
	t.Helper()
	if got := f.writtenPaths(); !slices.Equal(got, []string{"/a"}) {
		t.Errorf("WriteFile paths = %v, want only /a", got)
	}
	if n := f.td.carrier.placeDirCalls.count(); n != 0 {
		t.Errorf("PlaceDir was called %d times, want never", n)
	}
	if row := f.fileRow(t, "/a"); row.Writing || row.WrittenDigest != "" || row.Reason != "" || row.FailureNotified {
		t.Errorf("row /a = %+v, want nothing written and no failure", row)
	}
	if row := f.planRow(t); row.Converged != nil {
		t.Errorf("converged = %d, want NULL", *row.Converged)
	}
}

// TestWriteNotRunningStops checks that ErrNotRunning stops the whole of step 5
// without a failure and leaves converged unwritten.
func TestWriteNotRunningStops(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.seedStopCase(t, fmt.Errorf("%w: paused", ErrNotRunning))
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v, want nil", err)
		}
		f.expectStopped(t)
	})
}

// TestWriteBusyStopsWithoutFailure checks that ErrBusy stops step 5 without
// recording or reporting a failure.
func TestWriteBusyStopsWithoutFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &failureBus{}
		f := newConvergeFixture(t, e, withBus(bus))
		f.seedStopCase(t, fmt.Errorf("%w: snapshotting", ErrBusy))
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v, want nil", err)
		}
		f.expectStopped(t)
		if n := bus.published.count(); n != 0 {
			t.Errorf("%d failure events were published, want none", n)
		}
	})
}

// TestWriteGoneForgetsAfterRelease checks that ErrGone from a write stops the
// convergence, releases the lease and only then forgets the environment.
func TestWriteGoneForgetsAfterRelease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/a", "/b"), nil, nil)
		f.failWrites(fmt.Errorf("%w: destroyed", ErrGone), "/a")
		releasedFirst := false
		f.engine.forget = func(_ context.Context, env Environment) error {
			f.forgot.record(env)
			leases := f.td.leases.handed()
			releasedFirst = len(leases) == 1 && leases[0].releaseCalls.count() > 0
			return nil
		}
		if err := f.converge(false); err != nil {
			t.Fatalf("converge = %v, want nil", err)
		}
		if got := f.forgot.all(); !slices.Equal(got, []Environment{convergeEnv}) {
			t.Errorf("forget received %v, want %v", got, convergeEnv)
		}
		if !releasedFirst {
			t.Error("forget was called before the lease was released")
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/a"}) {
			t.Errorf("WriteFile paths = %v, want only /a", got)
		}
	})
}

// TestWriteOtherErrorRecordedOthersContinue checks that any other error is
// recorded on its row and reported once, that the other rows are still
// written, and that the convergence answers the failure without completing.
func TestWriteOtherErrorRecordedOthersContinue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &failureBus{}
		f := newConvergeFixture(t, e, withBus(bus))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/a", "/b", "/c"), nil, nil)
		diskFull := errors.New("disk full")
		f.failWrites(diskFull, "/b")
		f.td.expectLogs(t, writeFailedLog("/b", diskFull, "WriteFile of /b answers disk full"))
		if err := f.converge(true); !errors.Is(err, diskFull) {
			t.Fatalf("converge = %v, want the write failure", err)
		}
		if got := f.writtenPaths(); !slices.Equal(got, []string{"/a", "/b", "/c"}) {
			t.Errorf("WriteFile paths = %v, want all three", got)
		}
		for _, path := range []string{"/a", "/c"} {
			if row := f.fileRow(t, path); row.WrittenDigest != fileDigest("t") {
				t.Errorf("row %s = %+v, want it written", path, row)
			}
		}
		if row := f.fileRow(t, "/b"); row.Reason != reasonWriteFailed || !row.FailureNotified || row.Writing ||
			!row.Uncertain || row.WrittenDigest != "" {
			t.Errorf("row /b = %+v, want reason write-failed, reported, uncertain and not being written", row)
		}
		if got := bus.paths(t); !slices.Equal(got, []string{"/b"}) {
			t.Errorf("failure events = %v, want one for /b", got)
		}
		if row := f.planRow(t); row.Converged != nil {
			t.Errorf("converged = %d, want NULL", *row.Converged)
		}
	})
}

// TestWriteLeaseLostAbandons checks that a lease lost while the carrier writes
// makes the convergence give up in the transaction that would record the
// write: the row stays being written for the next convergence to redo.
func TestWriteLeaseLostAbandons(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e, withRealConstructors("newLeaser"))
		f.tokenValue("t")
		f.seedPlan(t, filesPlan("/f"), nil, nil)
		f.td.carrier.writeFileFn = func(context.Context, string, string, fs.FileMode, []byte) error {
			if err := f.td.database.session(t).Exec(`UPDATE `+plansTable+` SET lease_holder = ?`+
				` WHERE tenant_id = ? AND kind = ? AND id = ?`, "another-holder",
				tablesTestTenant, convergeEnv.Kind, convergeEnv.ID).Error; err != nil {
				t.Errorf("taking the lease over: %v", err)
			}
			return nil
		}
		f.td.expectLogs(t, leaseLostLog("WriteFile of /f hands the plan row's lease to another holder"))
		if err := f.converge(true); !errors.Is(err, errLeaseLost) {
			t.Fatalf("converge = %v, want errLeaseLost", err)
		}
		if row := f.fileRow(t, "/f"); !row.Writing || row.WrittenDigest != "" {
			t.Errorf("row = %+v, want it still being written with nothing recorded", row)
		}
		if row := f.planRow(t); row.Converged != nil {
			t.Errorf("converged = %d, want NULL", *row.Converged)
		}
	})
}

// TestWritePlacesDirs checks that a directory with a location is placed and
// marked placed, that a placed or lost one is not placed, and that a placed one
// is not placed again.
func TestWritePlacesDirs(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.td.uses.directoryFn = func(_ context.Context, _ credential.Holder, alias string) (credential.DirRef, error) {
			return credential.DirRef{Credential: alias, Path: "/srv/dirs/" + alias}, nil
		}
		f.seedPlan(t, Plan{}, convergeDirs(), nil)
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		calls := f.td.carrier.placeDirCalls.all()
		want := fakeDirCall{ID: convergeEnv.ID, Ref: credential.DirRef{Credential: "open", Path: "/srv/dirs/open"}, Target: "/home/a/open"}
		if len(calls) != 1 || calls[0] != want {
			t.Errorf("PlaceDir calls = %+v, want only %+v", calls, want)
		}
		dirs := f.dirs(t)
		if len(dirs) != 3 || !dirs[0].Placed || dirs[0].Reason != "" || !dirs[1].Placed || dirs[2].Placed {
			t.Errorf("dirs = %+v, want open and placed placed, lost not", dirs)
		}
		if row := f.planRow(t); row.Converged == nil {
			t.Error("converged is NULL after every directory was placed")
		}

		f.setPlan(t, map[string]any{"converged": nil})
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if n := f.td.carrier.placeDirCalls.count(); n != 1 {
			t.Errorf("PlaceDir was called %d times in all, want once", n)
		}
	})
}

// TestWriteDirFailureReportedOnce checks that a directory that cannot be placed
// records place-failed and is reported once until it is placed.
func TestWriteDirFailureReportedOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		bus := &failureBus{}
		f := newConvergeFixture(t, e, withBus(bus))
		f.td.uses.directoryFn = func(context.Context, credential.Holder, string) (credential.DirRef, error) {
			return credential.DirRef{Credential: "c1", Path: "/srv/dirs/c1"}, nil
		}
		f.seedPlan(t, Plan{}, []dirRecord{{Alias: "open", Credential: "c1", Target: "/home/a/open"}}, nil)
		refused := errors.New("mount refused")
		f.td.carrier.placeDirFn = func(context.Context, string, credential.DirRef, string) error { return refused }
		f.td.expectLogs(t, writeFailedLog("/home/a/open", refused, "PlaceDir of /home/a/open answers mount refused"))
		for range 2 {
			if err := f.converge(true); !errors.Is(err, refused) {
				t.Fatalf("converge = %v, want the placing failure", err)
			}
		}
		if n := f.td.carrier.placeDirCalls.count(); n != 2 {
			t.Errorf("PlaceDir was called %d times, want twice", n)
		}
		if got := bus.paths(t); !slices.Equal(got, []string{"/home/a/open"}) {
			t.Errorf("failure events = %v, want one for the directory", got)
		}
		if dir := f.dirs(t)[0]; dir.Placed || dir.Reason != reasonPlaceFailed || !dir.Notified {
			t.Errorf("dir = %+v, want it unplaced with reason place-failed, reported", dir)
		}

		f.td.carrier.placeDirFn = nil
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if dir := f.dirs(t)[0]; !dir.Placed || dir.Reason != "" || dir.Notified {
			t.Errorf("dir = %+v, want it placed without a reason or a report", dir)
		}
	})
}
