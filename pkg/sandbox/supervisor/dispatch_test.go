//go:build linux

package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func entryRun(t *testing.T, table handlerTable, args ...string) (code int, stderr string) {
	t.Helper()
	var errOut bytes.Buffer
	code = table.dispatch(context.Background(), args, invocation{Stderr: &errOut})
	return code, errOut.String()
}

func entryOneLine(t *testing.T, stderr string) {
	t.Helper()
	if strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") {
		t.Errorf("standard error = %q, want exactly one line", stderr)
	}
}

// TestDispatchUnknownSubcommand checks that a subcommand that is not in the set, has no handler, or
// is idle called with a version is refused with its own exit code and a one-line message that names
// the subcommand.
func TestDispatchUnknownSubcommand(t *testing.T) {
	table := handlerTable{}
	table.add(wire.SubStatus, func(context.Context, invocation) int { return 0 })
	for name, args := range map[string][]string{
		"not in the set":               {wire.Version, "frobnicate", "c1"},
		"idle with a version":          {wire.Version, "idle"},
		"in the set, nothing for it":   {wire.Version, string(wire.SubOutput), "c1"},
		"in the set, no handler, bare": {wire.Version, string(wire.SubWriteFile)},
	} {
		code, stderr := entryRun(t, table, args...)
		if code != exitUnknownSubcommand {
			t.Errorf("%s: exit code = %d, want %d", name, code, exitUnknownSubcommand)
		}
		entryOneLine(t, stderr)
		if !strings.Contains(stderr, args[1]) {
			t.Errorf("%s: standard error %q does not name the subcommand", name, stderr)
		}
	}
}

// TestDispatchVersionMismatch checks that a missing or different calling-convention version is
// refused with its own exit code and a one-line message that names the version and never the
// command ID.
func TestDispatchVersionMismatch(t *testing.T) {
	for _, args := range [][]string{{"0", "status"}, {"", "run", "c1"}, {}} {
		code, stderr := entryRun(t, handlerTable{}, args...)
		if code != exitVersionMismatch {
			t.Errorf("args %q: exit code = %d, want %d", args, code, exitVersionMismatch)
		}
		entryOneLine(t, stderr)
	}
	_, stderr := entryRun(t, handlerTable{}, "9", "run", "secret-id")
	if !strings.Contains(stderr, `"9"`) || strings.Contains(stderr, "secret-id") {
		t.Errorf("standard error = %q, want the version and no command ID", stderr)
	}
}

// TestDispatchMissingArguments checks that a missing subcommand, a missing, surplus or path-like
// command ID, and an argument given to idle are refused with the bad-arguments exit code and a
// one-line message that does not echo the argument.
func TestDispatchMissingArguments(t *testing.T) {
	table := handlerTable{}
	table.add(wire.SubRun, func(context.Context, invocation) int { return 0 })
	table.add(wire.SubStatus, func(context.Context, invocation) int { return 0 })
	for name, args := range map[string][]string{
		"no subcommand":       {wire.Version},
		"missing command ID":  {wire.Version, "run"},
		"extra argument":      {wire.Version, "status", "extra"},
		"command ID with dir": {wire.Version, "run", "../x"},
	} {
		code, stderr := entryRun(t, table, args...)
		if code != exitBadArguments {
			t.Errorf("%s: exit code = %d, want %d", name, code, exitBadArguments)
		}
		entryOneLine(t, stderr)
		if strings.Contains(stderr, "../x") {
			t.Errorf("%s: standard error %q echoes the command ID", name, stderr)
		}
	}

	code, stderr := entryRun(t, table, string(wire.SubIdle), "stray-argument")
	if code != exitBadArguments {
		t.Errorf("idle with an extra argument: exit code = %d, want %d", code, exitBadArguments)
	}
	entryOneLine(t, stderr)
	if !strings.Contains(stderr, `"idle"`) || strings.Contains(stderr, "stray-argument") {
		t.Errorf("idle with an extra argument: standard error %q, want it to name idle and not the argument", stderr)
	}
}

// TestDispatchExitCodesAreDistinct checks that the exit codes the dispatcher reserves for its own
// failures are distinct and clear of 0, of the shell's 126 and 127, and of the signal range.
func TestDispatchExitCodesAreDistinct(t *testing.T) {
	codes := []int{exitVersionMismatch, exitUnknownSubcommand, exitBadArguments}
	for i, c := range codes {
		if c == 0 || c == 126 || c == 127 || c >= 128 || slices.Index(codes, c) != i {
			t.Errorf("exit code %d at %d is zero, reserved or repeated", c, i)
		}
	}
}

// TestDispatchCallsHandler checks that dispatch hands the registered handler the caller's context,
// root, command ID and the three standard streams, returns the handler's exit code, and runs idle
// without a version or a command ID.
func TestDispatchCallsHandler(t *testing.T) {
	var got invocation
	var gotCtx context.Context
	table := handlerTable{}
	table.add(wire.SubInput, func(ctx context.Context, inv invocation) int {
		gotCtx, got = ctx, inv
		return 42
	})
	var idleCalled bool
	table.add(wire.SubIdle, func(_ context.Context, inv invocation) int {
		idleCalled = inv.CommandID == ""
		return 7
	})

	type ctxKey struct{}
	ctx := context.WithValue(context.Background(), ctxKey{}, "v")
	var in, out, errOut bytes.Buffer
	inv := invocation{Root: "/some/root", Stdin: &in, Stdout: &out, Stderr: &errOut}
	if code := table.dispatch(ctx, wire.Args(wire.SubInput, "cmd-1"), inv); code != 42 {
		t.Errorf("exit code = %d, want the handler's 42", code)
	}
	if gotCtx.Value(ctxKey{}) != "v" {
		t.Errorf("the handler did not receive the caller's context")
	}
	if got.Root != "/some/root" || got.CommandID != "cmd-1" || got.Stdin != &in || got.Stdout != &out || got.Stderr != &errOut {
		t.Errorf("handler invocation = %+v, want the root, ID and three streams passed in", got)
	}

	if code := table.dispatch(ctx, []string{"idle"}, inv); code != 7 || !idleCalled {
		t.Errorf("idle without a version: exit code %d, handler called with empty ID %v", code, idleCalled)
	}
	if errOut.Len() != 0 {
		t.Errorf("standard error = %q, want nothing on success", errOut.String())
	}
}

// TestRegisterTwicePanics checks that registering a subcommand twice, a name outside the set or a
// nil handler panics.
func TestRegisterTwicePanics(t *testing.T) {
	table := handlerTable{}
	h := func(context.Context, invocation) int { return 0 }
	table.add(wire.SubCancel, h)
	entryExpectPanic(t, "a second registration", func() { table.add(wire.SubCancel, h) })
	entryExpectPanic(t, "a subcommand outside the set", func() { table.add("frobnicate", h) })
	entryExpectPanic(t, "a nil handler", func() { table.add(wire.SubResize, nil) })
}

func entryExpectPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s did not panic", what)
		}
	}()
	f()
}

// TestRegistered checks registered against a stand-in global table, restored on cleanup, so the
// test leaves no registration behind and assumes nothing about the real handlers.
func TestRegistered(t *testing.T) {
	saved := handlers
	handlers = handlerTable{}
	t.Cleanup(func() { handlers = saved })

	register(wire.SubDiscard, func(context.Context, invocation) int { return 0 })
	if !registered(wire.SubDiscard) {
		t.Errorf("registered(discard) = false after registering it, want true")
	}
	if registered(wire.SubStatus) {
		t.Errorf("registered(status) = true without a registration, want false")
	}
}

// TestHandlerTableReportsRegistration checks that a handler table reports a subcommand as present
// only after it is added, and that a name outside the set is never reported as registered.
func TestHandlerTableReportsRegistration(t *testing.T) {
	table := handlerTable{}
	if table.has(wire.SubDiscard) {
		t.Errorf("an empty table reports discard as registered")
	}
	table.add(wire.SubDiscard, func(context.Context, invocation) int { return 0 })
	if !table.has(wire.SubDiscard) || table.has(wire.SubStatus) {
		t.Errorf("table reports discard %v and status %v, want true and false",
			table.has(wire.SubDiscard), table.has(wire.SubStatus))
	}
	if registered("frobnicate") {
		t.Errorf("the global table reports a subcommand outside the set as registered")
	}
}

// entryCheckNewSubcommand checks sub against a table of its own and against the global table: a
// stand-in is reached with no command ID, a command ID is refused with the bad-arguments exit code,
// and a global table without a handler for sub answers the unknown-subcommand exit code with one
// line.
func entryCheckNewSubcommand(t *testing.T, sub wire.Subcommand) {
	t.Helper()
	var reached int
	var gotID string
	table := handlerTable{}
	table.add(sub, func(_ context.Context, inv invocation) int {
		reached++
		gotID = inv.CommandID
		return 23
	})
	code, stderr := entryRun(t, table, wire.Version, string(sub))
	if code != 23 || reached != 1 || gotID != "" {
		t.Errorf("exit code %d, handler reached %d times with command ID %q, want 23, once, empty", code, reached, gotID)
	}
	if stderr != "" {
		t.Errorf("standard error = %q, want nothing on success", stderr)
	}

	code, stderr = entryRun(t, table, wire.Version, string(sub), "c1")
	if code != exitBadArguments || reached != 1 {
		t.Errorf("with a command ID: exit code %d, handler reached %d times, want %d and still once", code, reached, exitBadArguments)
	}
	entryOneLine(t, stderr)
	if strings.Contains(stderr, "c1") {
		t.Errorf("standard error %q echoes the command ID", stderr)
	}

	saved := handlers
	handlers = handlerTable{}
	t.Cleanup(func() { handlers = saved })
	var errOut bytes.Buffer
	code = dispatch(context.Background(), []string{wire.Version, string(sub)}, invocation{Stderr: &errOut})
	if code != exitUnknownSubcommand {
		t.Errorf("without a handler: exit code = %d, want %d", code, exitUnknownSubcommand)
	}
	entryOneLine(t, errOut.String())
	if !strings.Contains(errOut.String(), string(sub)) {
		t.Errorf("standard error %q does not name the subcommand", errOut.String())
	}
}

// TestDispatchRemoveFile checks that remove-file takes the version and the subcommand and no
// command ID, and that it answers as unknown while no handler is registered for it.
func TestDispatchRemoveFile(t *testing.T) { entryCheckNewSubcommand(t, wire.SubRemoveFile) }

// TestDispatchServeCalls checks that serve-calls takes the version and the subcommand and no
// command ID, and that it answers as unknown while no handler is registered for it.
func TestDispatchServeCalls(t *testing.T) { entryCheckNewSubcommand(t, wire.SubServeCalls) }

// TestCallByProgramName checks that a program named call, by any path whose last element is that of
// wire.CallPath, runs the call entry with the arguments after its name, and that every other name,
// call given as a subcommand included, runs dispatch.
func TestCallByProgramName(t *testing.T) {
	type run struct {
		entry string
		args  []string
	}
	var got []run
	record := func(entry string) entryFunc {
		return func(_ context.Context, args []string, _ invocation) int {
			got = append(got, run{entry, args})
			return len(got)
		}
	}
	entries := entryPoints{call: record("call"), dispatch: record("dispatch")}

	for name, tc := range map[string]struct {
		argv []string
		want run
	}{
		"full path":               {[]string{wire.CallPath, "svc"}, run{"call", []string{"svc"}}},
		"relative":                {[]string{"call", "svc"}, run{"call", []string{"svc"}}},
		"relative with a dir":     {[]string{"./x/call", "svc"}, run{"call", []string{"svc"}}},
		"no arguments":            {[]string{wire.CallPath}, run{"call", []string{}}},
		"surplus arguments":       {[]string{"call", "a", "b"}, run{"call", []string{"a", "b"}}},
		"the supervisor":          {[]string{"/.speed-sandbox/abc", wire.Version, "status", "c1"}, run{"dispatch", []string{wire.Version, "status", "c1"}}},
		"idle":                    {[]string{"/.speed-sandbox/abc", "idle"}, run{"dispatch", []string{"idle"}}},
		"call as a subcommand":    {[]string{"/.speed-sandbox/abc", wire.Version, "call"}, run{"dispatch", []string{wire.Version, "call"}}},
		"call as an argument":     {[]string{"/bin/other", "call"}, run{"dispatch", []string{"call"}}},
		"a longer name":           {[]string{"/x/recall", "svc"}, run{"dispatch", []string{"svc"}}},
		"a directory called call": {[]string{"/call/supervisor", "idle"}, run{"dispatch", []string{"idle"}}},
		"no program name":         {nil, run{"dispatch", nil}},
	} {
		got = nil
		code := entries.run(context.Background(), tc.argv, invocation{})
		if len(got) != 1 || code != 1 {
			t.Errorf("%s: %d entries ran, exit code %d, want one and 1", name, len(got), code)
			continue
		}
		if got[0].entry != tc.want.entry || !slices.Equal(got[0].args, tc.want.args) {
			t.Errorf("%s: ran %s with %q, want %s with %q", name, got[0].entry, got[0].args, tc.want.entry, tc.want.args)
		}
	}
}
