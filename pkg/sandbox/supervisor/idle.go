//go:build linux

package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() { register(wire.SubIdle, idleHandler) }

// idleHandler is the sandbox's main process: idleServe on the production paths.
func idleHandler(ctx context.Context, inv invocation) int {
	return idleServe(ctx, inv.Root, wire.GenerationPath, inv.Stderr)
}

// idleServe records the image's working directory, declares the commands of an earlier boot
// lost, then waits until ctx ends or SIGTERM arrives. It keeps one thread: threads count
// against the instance's process limit.
func idleServe(ctx context.Context, root, generationPath string, stderr io.Writer) int {
	runtime.GOMAXPROCS(1)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer stop()
	idleSettle(root, generationPath, stderr)
	idleWait(ctx)
	return 0
}

// idleSettle does the idle process's one-time work. Failures are reported on stderr and do not
// stop the process, so the sandbox keeps its main process whatever the record directory holds.
func idleSettle(root, generationPath string, stderr io.Writer) {
	// The working directory goes first: it shortens the window in which a run has to wait for it.
	idleWriteWorkDir(root, stderr)
	generation, err := persistReadGeneration(generationPath)
	if err != nil {
		complain(stderr, "idle: %v; earlier commands are not examined\n", err)
		return
	}
	idleMarkLost(root, generation, stderr)
}

// idleWait blocks until ctx ends. The ticker keeps the runtime from deciding that every
// goroutine is asleep.
func idleWait(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// idleWriteWorkDir writes the current directory to <root>/workdir.
func idleWriteWorkDir(root string, stderr io.Writer) {
	dir, err := os.Getwd()
	if err != nil {
		complain(stderr, "idle: working directory: %v\n", err)
		return
	}
	if err := persistWriteFile(filepath.Join(root, wire.WorkDirFile), []byte(dir)); err != nil {
		complain(stderr, "idle: %v\n", err)
	}
}

// idleMarkLost writes a status with reason lost for every command that booted before
// generation and has none. A command with no readable boot, or booted in this generation or
// a later one, is left alone, as is any entry that is not a directory.
func idleMarkLost(root string, generation int64, stderr io.Writer) {
	entries, err := os.ReadDir(filepath.Join(root, wire.CommandsDir))
	if err != nil {
		if !os.IsNotExist(err) {
			complain(stderr, "idle: list commands: %v\n", err)
		}
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, _, err := wire.ParseArgs(wire.Args(wire.SubCancel, e.Name())); err != nil {
			continue
		}
		if err := idleMarkOneLost(wire.CommandDir(root, e.Name()), generation); err != nil {
			complain(stderr, "idle: command %s: %v\n", e.Name(), err)
		}
	}
}

func idleMarkOneLost(dir string, generation int64) error {
	p, err := persistReadSmall(filepath.Join(dir, wire.BootFile), persistGenerationLimit)
	if err != nil {
		return nil
	}
	booted, ok := wire.DecodeBoot(p)
	if !ok || booted >= generation {
		return nil
	}
	statusPath := filepath.Join(dir, wire.StatusFile)
	if _, err := os.Lstat(statusPath); err == nil { //nolint:gosec // G703: dir is a validated command directory under the record root.
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if outcome, err := persistCreateExclusive(filepath.Join(dir, wire.ClaimFile)); outcome == persistFailed {
		return err
	}
	return persistWriteFile(statusPath, wire.EncodeStatus(wire.Status{
		Reason:       "lost",
		FinishedAt:   time.Now().UTC(),
		StdoutLength: idleStreamLength(filepath.Join(dir, wire.StdoutDir)),
		StderrLength: idleStreamLength(filepath.Join(dir, wire.StderrDir)),
	}))
}

// idleStreamLength returns the end of the last segment in a stream directory, zero when there
// is none. Only regular files with a segment name count.
func idleStreamLength(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var length int64
	for _, e := range entries {
		offset, err := wire.ParseSegmentName(e.Name())
		if err != nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if end := offset + info.Size(); end > length {
			length = end
		}
	}
	return length
}
