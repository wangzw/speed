package delivery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// The sequence, converge_at and configuration digest the finish cases seed,
// which a convergence that does not finish leaves as they are.
const (
	finishSequence     = 7
	finishStaleDigest  = "stale-digest"
	finishSeededOffset = -time.Hour
)

// seedFinish seeds convergeEnv's plan row holding p and dirs with the finish
// cases' converge_at and digest, at change sequence finishSequence.
func (f *convergeFixture) seedFinish(t *testing.T, p Plan, dirs []dirRecord) {
	t.Helper()
	f.td.uses.setSequence(finishSequence)
	f.seedPlan(t, p, dirs, func(r *planRow) {
		r.ConvergeAt = new(testEpoch.Add(finishSeededOffset).UnixMilli())
		r.ConfigDigest = finishStaleDigest
	})
}

// expectUnfinished fails the case unless converged, converge_at and the
// configuration digest are as seedFinish wrote them.
func (f *convergeFixture) expectUnfinished(t *testing.T) {
	t.Helper()
	row := f.planRow(t)
	if row.Converged != nil || row.ConvergeAt == nil || *row.ConvergeAt != testEpoch.Add(finishSeededOffset).UnixMilli() ||
		row.ConfigDigest != finishStaleDigest {
		t.Errorf("plan row = %+v, want converged, converge_at and config_digest left as seeded", row)
	}
}

// expectFinished fails the case unless converged is finishSequence and the
// configuration digest this replica's.
func (f *convergeFixture) expectFinished(t *testing.T) {
	t.Helper()
	digest, err := f.td.d.configDigest(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if row := f.planRow(t); row.Converged == nil || *row.Converged != finishSequence || row.ConfigDigest != digest {
		t.Errorf("plan row = %+v, want converged %d and config_digest %q", row, finishSequence, digest)
	}
}

// TestFinishWritesConvergedOnlyWhenComplete checks that converged, converge_at
// and the configuration digest are written when everything is in line, and
// left as they are when any condition fails.
func TestFinishWritesConvergedOnlyWhenComplete(t *testing.T) {
	directory := func(err error) func(context.Context, credential.Holder, string) (credential.DirRef, error) {
		return func(context.Context, credential.Holder, string) (credential.DirRef, error) {
			if err != nil {
				return credential.DirRef{}, err
			}
			return credential.DirRef{Credential: "c1", Path: "/srv/dirs/c1"}, nil
		}
	}
	dirs := []dirRecord{{Alias: "open", Credential: "c1", Target: "/home/a/open"}}
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("complete", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.td.uses.directoryFn = directory(nil)
			f.seedFinish(t, filesPlan("/f"), dirs)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectFinished(t)
			if row := f.planRow(t); row.ConvergeAt != nil {
				t.Errorf("converge_at = %d, want NULL without an expiry", *row.ConvergeAt)
			}
		})
		t.Run("a row failed", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.seedFinish(t, filesPlan("/f"), nil)
			f.failWrites(errDiskFull, "/f")
			f.td.expectLogs(t, writeFailedLog("/f", errDiskFull, "WriteFile of /f answers disk full"))
			if err := f.converge(true); !errors.Is(err, errDiskFull) {
				t.Fatalf("converge = %v, want the write failure", err)
			}
			f.expectUnfinished(t)
		})
		t.Run("a row was cut short", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.seedFinish(t, filesPlan("/f"), nil)
			f.td.carrier.writeFileFn = func(ctx context.Context, _ string, _ string, _ fs.FileMode, _ []byte) error {
				f.td.manual.Advance(f.td.tunables.WriteTimeout)
				<-ctx.Done()
				return ctx.Err()
			}
			f.td.expectLogs(t, writeFailedLog("/f", context.DeadlineExceeded, "WriteFile of /f outlasts write-timeout"))
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectUnfinished(t)
		})
		t.Run("an item is deferred", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.td.carrier.Info.Arch = ""
			f.tokenValue("t")
			f.seedFinish(t, helperPlan(helperTargetOf(protocolGit, helperPath, "gh")), nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectUnfinished(t)
		})
		t.Run("a conf row holds the placeholder of a failed channel", func(t *testing.T) {
			f := newHelperFixture(t, e)
			f.tokenValue("t")
			f.td.carrier.helperChannelFn = func(context.Context, string) ([]byte, error) { return nil, errDiskFull }
			f.td.expectLogs(t, writeFailedLog(confPath, errNoChannel, "HelperChannel answers disk full, which defers the conf row"))
			f.seedFinish(t, helperPlan(helperTargetOf(protocolGit, helperPath, "gh")), nil)
			if err := f.converge(true); !errors.Is(err, errNoChannel) {
				t.Fatalf("converge = %v, want the channel failure", err)
			}
			placeholder := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classConf, confPath}]
			if placeholder.DesiredDigest != "" || placeholder.WrittenDigest != "" || placeholder.Reason != reasonWriteFailed ||
				!placeholder.FailureNotified {
				t.Fatalf("conf row = %+v, want the placeholder of a reported failure", placeholder)
			}
			f.expectUnfinished(t)

			f.td.carrier.helperChannelFn = func(context.Context, string) ([]byte, error) {
				return nil, fmt.Errorf("%w: restarting", ErrBusy)
			}
			if err := f.converge(true); err != nil {
				t.Fatalf("converge with the channel busy = %v", err)
			}
			f.expectUnfinished(t)
		})
		t.Run("the carrier is busy", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.seedFinish(t, filesPlan("/f"), nil)
			f.failWrites(fmt.Errorf("%w: snapshotting", ErrBusy), "/f")
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectUnfinished(t)
		})
		t.Run("a directory has no location", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.td.uses.directoryFn = directory(errors.New("directory store unreachable"))
			f.seedFinish(t, filesPlan("/f"), dirs)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectUnfinished(t)
		})
		t.Run("a directory is unavailable", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.td.uses.directoryFn = directory(fmt.Errorf("%w: disabled", credential.ErrUnavailable))
			f.seedFinish(t, filesPlan("/f"), dirs)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectFinished(t)
		})
		t.Run("an alias is pending", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.setState("later", noValueState(credential.ReasonPending))
			f.seedFinish(t, filesPlan("/f"), nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectUnfinished(t)
		})
	})
}

// TestFinishRecordsEarliestExpiry checks that converge_at takes the earliest
// expiry among the values the snapshot has or keeps, and NULL when none has
// one.
func TestFinishRecordsEarliestExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("earliest", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			late, early, earliest := testEpoch.Add(2*time.Hour), testEpoch.Add(time.Hour), testEpoch.Add(30*time.Minute)
			f.setValue("gh", map[string]string{"token": "t"}, 1, &late)
			f.setValue("aws", map[string]string{"key": "k"}, 1, &early)
			f.setState("old", credential.UseState{Outcome: credential.OutcomeKeep, Value: convergeValue(nil, 1, &earliest)})
			f.setState("none", noValueState(credential.ReasonUpstream))
			f.seedFinish(t, filePlan("/f", "${gh.token}${aws.key}", 0), nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectFinished(t)
			if row := f.planRow(t); row.ConvergeAt == nil || *row.ConvergeAt != earliest.UnixMilli() {
				t.Errorf("converge_at = %v, want %d", row.ConvergeAt, earliest.UnixMilli())
			}
		})
		t.Run("none", func(t *testing.T) {
			f := newConvergeFixture(t, e)
			f.tokenValue("t")
			f.seedFinish(t, filesPlan("/f"), nil)
			if err := f.converge(true); err != nil {
				t.Fatalf("converge = %v", err)
			}
			f.expectFinished(t)
			if row := f.planRow(t); row.ConvergeAt != nil {
				t.Errorf("converge_at = %d, want NULL", *row.ConvergeAt)
			}
		})
	})
}

// TestFinishSkippedWhenPlanVersionChanged checks that a plan written while the
// convergence runs, as Apply would, keeps the convergence from finishing.
func TestFinishSkippedWhenPlanVersionChanged(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.seedFinish(t, filesPlan("/f"), nil)
		f.td.carrier.writeFileFn = func(context.Context, string, string, fs.FileMode, []byte) error {
			f.setPlan(t, map[string]any{"plan_version": 2})
			return nil
		}
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		if row := f.fileRow(t, "/f"); row.WrittenDigest != fileDigest("t") {
			t.Errorf("row = %+v, want the write recorded", row)
		}
		f.expectUnfinished(t)
	})
}

// TestFinishWritesConfigDigest checks that a convergence brought about by a
// changed configuration records the new configuration digest.
func TestFinishWritesConfigDigest(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newConvergeFixture(t, e)
		f.tokenValue("t")
		f.td.uses.setSequence(finishSequence)
		f.seedPlan(t, filesPlan("/f"), nil, func(r *planRow) {
			r.Converged, r.ConfigDigest = new(int64(finishSequence)), finishStaleDigest
		})
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		f.expectFinished(t)
		first := f.planRow(t).ConfigDigest

		f.td.creds.kindsFn = func(context.Context) ([]credential.KindInfo, error) {
			return []credential.KindInfo{{Name: "github"}}, nil
		}
		if err := f.converge(true); err != nil {
			t.Fatalf("converge = %v", err)
		}
		f.expectFinished(t)
		if f.planRow(t).ConfigDigest == first {
			t.Error("the configuration digest did not follow the enabled kinds")
		}
	})
}
