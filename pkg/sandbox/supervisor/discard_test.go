//go:build linux

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func discardTestHandler(timing lostTiming) handler {
	return func(ctx context.Context, inv invocation) int { return discardCall(ctx, inv, timing) }
}

func discardTestCall(t *testing.T, r *queryRecord) cancelTestAnswer {
	t.Helper()
	return cancelTestCall(t, discardTestHandler(cancelTestTiming()), wire.DiscardRequest{}, r.Root, r.ID)
}

func discardTestSegments(t *testing.T, r *queryRecord) []string {
	t.Helper()
	var names []string
	for _, stream := range []string{wire.StdoutDir, wire.StderrDir} {
		entries, err := os.ReadDir(r.Path(stream))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			names = append(names, filepath.Join(stream, e.Name()))
		}
	}
	return names
}

// TestDiscardThroughCtl checks that a discard call reaches a running command through its ctl
// socket, once per call and repeatably, and leaves the deletion of segments to the supervisor that
// owns the command.
func TestDiscardThroughCtl(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Segment(wire.StdoutDir, 0, []byte("kept"))
	ops := cancelTestListen(t, r)

	for range 2 {
		cancelTestWantOK(t, discardTestCall(t, r))
	}
	if got := ops.get(); len(got) != 2 || got[0] != wire.CtlDiscard || got[1] != wire.CtlDiscard {
		t.Fatalf("ctl ops = %v, want two discards", got)
	}
	if got := discardTestSegments(t, r); len(got) != 1 {
		t.Errorf("segments = %v, want them left to the supervisor process", got)
	}
}

// TestDiscardCtlDropsDeletesDirectly checks that when the ctl connection is dropped after the
// command has settled the discard call deletes the segments itself, and that without a status it
// fails after its time budget and keeps them.
func TestDiscardCtlDropsDeletesDirectly(t *testing.T) {
	t.Run("status present", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		r.Segment(wire.StdoutDir, 0, []byte("a"))
		r.Segment(wire.StderrDir, 0, []byte("b"))
		queryListenCtl(t, r.Dir(), func(conn net.Conn) {
			_ = queryFrames{conn}.read(t)
			r.Status(wire.Status{Reason: "exited", FinishedAt: time.Unix(1700000000, 0).UTC()})
		})

		cancelTestWantOK(t, discardTestCall(t, r))

		if got := discardTestSegments(t, r); len(got) != 0 {
			t.Errorf("segments left: %v", got)
		}
	})
	t.Run("status absent fails the call after the budget", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		r.Segment(wire.StdoutDir, 0, []byte("a"))
		srv := cancelTestDropper(t, r, 0, nil)

		ans := cancelTestCall(t, discardTestHandler(cancelTestShortTiming()), wire.DiscardRequest{}, r.Root, r.ID)

		if ans.Exit != cancelFailed || ans.Header || ans.End {
			t.Fatalf("answer = %+v, want a failed call with no frames", ans)
		}
		if got := discardTestSegments(t, r); len(got) != 1 {
			t.Errorf("segments = %v, want them kept", got)
		}
		if n := srv.Accepted(); n < 2 {
			t.Errorf("connections = %d, want the call to judge again until its budget ran out", n)
		}
	})
}

// TestDiscardCtlDropsStatusLater checks that a discard call whose ctl connection keeps being
// dropped judges the command again after each drop and deletes the segments once the status
// appears.
func TestDiscardCtlDropsStatusLater(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Segment(wire.StdoutDir, 0, []byte("a"))
	r.Segment(wire.StderrDir, 0, []byte("b"))
	want := wire.Status{Reason: "exited", FinishedAt: time.Unix(1700000000, 0).UTC()}
	srv := cancelTestDropper(t, r, 3, &want)

	cancelTestWantOK(t, discardTestCall(t, r))

	if got := discardTestSegments(t, r); len(got) != 0 {
		t.Errorf("segments left: %v", got)
	}
	if n := srv.Accepted(); n != 3 {
		t.Errorf("connections = %d, want 3: the call judged the command again after each drop", n)
	}
}

// discardTestHostile replaces the record file name of r with a symbolic link or a FIFO.
func discardTestHostile(t *testing.T, r *queryRecord, name string, fifo bool) {
	t.Helper()
	path := r.Path(name)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var err error
	if fifo {
		err = syscall.Mkfifo(path, 0o644)
	} else {
		err = os.Symlink("/etc/hostname", path)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestDiscardUnreachableDeletesOnEitherRecord checks that a command whose ctl socket is unreachable
// is judged finished by either a readable status or a readable claim, so its segments are deleted
// even when the other record cannot be opened.
func TestDiscardUnreachableDeletesOnEitherRecord(t *testing.T) {
	exited := wire.Status{Reason: "exited", FinishedAt: time.Unix(1700000000, 0).UTC()}
	for name, setup := range map[string]func(t *testing.T, r *queryRecord){
		"status readable, claim a symbolic link": func(t *testing.T, r *queryRecord) {
			r.Status(exited)
			discardTestHostile(t, r, wire.ClaimFile, false)
		},
		"claim readable, status a FIFO": func(t *testing.T, r *queryRecord) {
			r.Claim()
			discardTestHostile(t, r, wire.StatusFile, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			setup(t, r)
			r.Segment(wire.StdoutDir, 0, []byte("a"))
			r.Segment(wire.StderrDir, 0, []byte("b"))

			cancelTestWantOK(t, discardTestCall(t, r))

			if got := discardTestSegments(t, r); len(got) != 0 {
				t.Errorf("segments left: %v", got)
			}
		})
	}
}

// TestDiscardUnreachableUnjudgeableRecord checks that when neither the claim nor the status can be
// opened, or the claim cannot be opened and there is no status, the discard call fails (keeping the
// segments in the first case), and that it deletes nothing for a command that has no claim.
func TestDiscardUnreachableUnjudgeableRecord(t *testing.T) {
	t.Run("neither record can be opened", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		discardTestHostile(t, r, wire.ClaimFile, false)
		discardTestHostile(t, r, wire.StatusFile, true)
		r.Segment(wire.StdoutDir, 0, []byte("a"))

		ans := discardTestCall(t, r)

		if ans.Exit != cancelFailed || ans.Header || ans.End {
			t.Fatalf("answer = %+v, want a failed call with no frames", ans)
		}
		if got := discardTestSegments(t, r); len(got) != 1 {
			t.Errorf("segments = %v, want them kept", got)
		}
	})
	t.Run("claim cannot be opened and there is no status", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		discardTestHostile(t, r, wire.ClaimFile, false)
		r.Segment(wire.StdoutDir, 0, []byte("a"))

		ans := discardTestCall(t, r)

		if ans.Exit != cancelFailed || ans.Header || ans.End {
			t.Fatalf("answer = %+v, want a failed call with no frames", ans)
		}
	})
	t.Run("no claim and a status that cannot be opened is nothing to delete", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		discardTestHostile(t, r, wire.StatusFile, true)
		r.Segment(wire.StdoutDir, 0, []byte("a"))

		cancelTestWantOK(t, discardTestCall(t, r))

		if got := discardTestSegments(t, r); len(got) != 1 {
			t.Errorf("segments = %v, want them untouched", got)
		}
	})
}

// TestDiscardWithoutMonitorDeletesSegments checks that discarding a command that has a claim or a
// status but no live supervisor deletes its regular segment files and leaves symbolic links, named
// pipes and foreign names alone, and that repeating the call succeeds.
func TestDiscardWithoutMonitorDeletesSegments(t *testing.T) {
	for name, setup := range map[string]func(r *queryRecord){
		"claim only": func(r *queryRecord) { r.Claim() },
		"status only": func(r *queryRecord) {
			r.Status(wire.Status{Reason: "exited", FinishedAt: time.Unix(1700000000, 0).UTC()})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			setup(r)
			r.Segment(wire.StdoutDir, 0, []byte("a"))
			r.Segment(wire.StdoutDir, wire.SegmentSize, []byte("b"))
			r.Segment(wire.StderrDir, 0, []byte("c"))

			outside := filepath.Join(r.Root, "outside")
			if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(wire.StdoutDir, wire.SegmentName(2*wire.SegmentSize))
			if err := os.Symlink(outside, r.Path(link)); err != nil {
				t.Fatal(err)
			}
			fifo := filepath.Join(wire.StderrDir, wire.SegmentName(wire.SegmentSize))
			if err := syscall.Mkfifo(r.Path(fifo), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(r.Path(wire.StdoutDir, "notes"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}

			cancelTestWantOK(t, discardTestCall(t, r))

			got := map[string]bool{}
			for _, n := range discardTestSegments(t, r) {
				got[n] = true
			}
			if len(got) != 3 || !got[link] || !got[fifo] || !got[filepath.Join(wire.StdoutDir, "notes")] {
				t.Errorf("entries left = %v, want only the link, the FIFO and the foreign name", got)
			}
			if b, err := os.ReadFile(outside); err != nil || string(b) != "secret" {
				t.Errorf("the file behind the link: %q, %v", b, err)
			}
			if _, ok := cancelTestStatus(t, r); name == "claim only" && ok {
				t.Error("discard wrote a status")
			}
			cancelTestWantOK(t, discardTestCall(t, r))
		})
	}
}

// TestDiscardUnstartedIsNoop checks that discarding a command that never started succeeds without
// creating a command directory or a claim and without touching existing segments.
func TestDiscardUnstartedIsNoop(t *testing.T) {
	t.Run("no command directory", func(t *testing.T) {
		root := t.TempDir()
		r := &queryRecord{t: t, Root: root, ID: "c1"}
		cancelTestWantOK(t, discardTestCall(t, r))
		if _, err := os.Lstat(wire.CommandDir(root, "c1")); err == nil {
			t.Error("discard made the command directory")
		}
	})
	t.Run("directory without claim", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Segment(wire.StdoutDir, 0, []byte("a"))
		cancelTestWantOK(t, discardTestCall(t, r))
		if got := discardTestSegments(t, r); len(got) != 1 {
			t.Errorf("segments = %v, want them untouched", got)
		}
		if _, err := os.Lstat(r.Path(wire.ClaimFile)); err == nil {
			t.Error("discard made a claim")
		}
	})
}
