package core_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	preparePanicValue = "prepare-panic-value"
	newPanicValue     = "new-panic-value"
	migratePanicValue = "migrate-panic-value"
	initPanicValue    = "init-panic-value"
	startPanicValue   = "start-panic-value"
	servePanicValue   = "serve-panic-value"
	actionPanicValue  = "action-panic-value"
	stopPanicValue    = "stop-panic-value"
	closePanicValue   = "close-panic-value"
)

func panickedPrepare(context.Context, *core.Registry) (core.Enablement, error) {
	panic(preparePanicValue)
}

func panickedNew(context.Context, *core.Registry) (any, error) {
	panic(newPanicValue)
}

func panickedMigrate(context.Context, *core.Registry, any) error {
	panic(migratePanicValue)
}

func panickedInit(context.Context, *core.Registry, any) error {
	panic(initPanicValue)
}

func panickedStart(context.Context, *core.Registry, any) error {
	panic(startPanicValue)
}

func panickedServe(context.Context, *core.Registry, any) error {
	panic(servePanicValue)
}

func panickedAction(context.Context, *core.Registry) error {
	panic(actionPanicValue)
}

func panickedStop(context.Context, *core.Registry, any) error {
	panic(stopPanicValue)
}

func panickedClose(context.Context, *core.Registry, any) error {
	panic(closePanicValue)
}

func panickedCanceled(context.Context, *core.Registry, any) error {
	panic(context.Canceled)
}

func panickedNil(context.Context, *core.Registry, any) error {
	panicWith(nil)
	return nil
}

// panicWith panics with whatever value it is handed, so panickedNil does not write a literal
// panic(nil), which govet's nilness check reports.
func panicWith(v any) { panic(v) }

// recordingModule builds a module whose Stop and Close record the calls.
func recordingModule(p *probe, name string) core.Module {
	return core.Module{
		Name: name,
		New: func(context.Context, *core.Registry) (any, error) {
			return &box{id: name}, nil
		},
		Stop: func(context.Context, *core.Registry, any) error {
			p.record("stop %s", name)
			return nil
		},
		Close: func(context.Context, *core.Registry, any) error {
			p.record("close %s", name)
			return nil
		},
	}
}

// callWithoutEscape runs call on another goroutine bounded by coretest.Scale and fails the case
// when a panic escapes instead of a return.
func callWithoutEscape(t *testing.T, call func() error) error {
	t.Helper()
	type outcome struct {
		err     error
		escaped any
		threw   bool
	}
	done := make(chan outcome, 1)
	go func() {
		returned := false
		defer func() {
			if !returned {
				done <- outcome{escaped: recover(), threw: true}
			}
		}()
		err := call()
		returned = true
		done <- outcome{err: err}
	}()
	select {
	case out := <-done:
		if out.threw {
			t.Fatalf("the call did not return; a panic escaped it: %v", out.escaped)
		}
		return out.err
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the call blocked where it had nothing left to do")
		return nil
	}
}

func driveWithoutEscape(t *testing.T, reg *core.Registry, d core.Drive) error {
	t.Helper()
	return callWithoutEscape(t, func() error { return reg.Drive(t.Context(), d) })
}

// TestACallbackPanicIsRecoveredAndRolledBack checks that a panic in each stage callback or in the
// action is returned as a *CallbackPanic after the drive rolls back every constructed instance.
func TestACallbackPanicIsRecoveredAndRolledBack(t *testing.T) {
	const (
		panicker = "z-panicker"
		usual    = "stop z-panicker,stop earlier,close z-panicker,close earlier"
		partial  = "stop earlier,close earlier"
	)
	cases := []struct {
		name      string
		depth     core.Stage
		setup     func(*core.Module)
		action    func(context.Context, *core.Registry) error
		module    string
		callback  string
		value     string
		stackFunc string
		supplied  bool
		events    string
	}{
		{
			name:      "Prepare",
			depth:     core.StagePrepare,
			setup:     func(m *core.Module) { m.Prepare = panickedPrepare },
			module:    panicker,
			callback:  "Prepare",
			value:     preparePanicValue,
			stackFunc: "panickedPrepare",
			supplied:  true,
			events:    partial,
		},
		{
			name:      "New",
			depth:     core.StageNew,
			setup:     func(m *core.Module) { m.New = panickedNew },
			module:    panicker,
			callback:  "New",
			value:     newPanicValue,
			stackFunc: "panickedNew",
			events:    partial,
		},
		{
			name:      "Migrate",
			depth:     core.StageMigrate,
			setup:     func(m *core.Module) { m.Migrate = panickedMigrate },
			module:    panicker,
			callback:  "Migrate",
			value:     migratePanicValue,
			stackFunc: "panickedMigrate",
			events:    usual,
		},
		{
			name:      "Init",
			depth:     core.StageInit,
			setup:     func(m *core.Module) { m.Init = panickedInit },
			module:    panicker,
			callback:  "Init",
			value:     initPanicValue,
			stackFunc: "panickedInit",
			events:    usual,
		},
		{
			name:      "Start",
			depth:     core.StageStart,
			setup:     func(m *core.Module) { m.Start = panickedStart },
			module:    panicker,
			callback:  "Start",
			value:     startPanicValue,
			stackFunc: "panickedStart",
			events:    usual,
		},
		{
			name:      "Serve",
			depth:     core.StageServe,
			setup:     func(m *core.Module) { m.Serve = panickedServe },
			module:    panicker,
			callback:  "Serve",
			value:     servePanicValue,
			stackFunc: "panickedServe",
			events:    usual,
		},
		{
			name:      "Action",
			depth:     core.StageNew,
			action:    panickedAction,
			callback:  "Action",
			value:     actionPanicValue,
			stackFunc: "panickedAction",
			events:    usual,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &probe{}
			reg := core.New()
			earlier := recordingModule(p, "earlier")
			panicking := recordingModule(p, panicker)
			if c.setup != nil {
				c.setup(&panicking)
			}
			register(reg, earlier, panicking)
			if c.supplied {
				reg.Supply(&box{id: "earlier"}, "earlier")
			}

			err := driveWithoutEscape(t, reg, core.Drive{
				Depth:        c.depth,
				Participants: []string{"earlier", panicker},
				Action:       c.action,
			})

			if !errors.Is(err, core.ErrCallbackPanicked) {
				t.Fatalf("Drive returned %v, want an error matching ErrCallbackPanicked", err)
			}
			var cp *core.CallbackPanic
			if !errors.As(err, &cp) {
				t.Fatalf("Drive returned %v, want a *CallbackPanic", err)
			}
			if cp.Module != c.module {
				t.Errorf("CallbackPanic.Module = %q, want %q", cp.Module, c.module)
			}
			if cp.Callback != c.callback {
				t.Errorf("CallbackPanic.Callback = %q, want %q", cp.Callback, c.callback)
			}
			if cp.Value != c.value {
				t.Errorf("CallbackPanic.Value = %#v, want %#v", cp.Value, c.value)
			}
			if len(cp.Stack) == 0 {
				t.Error("CallbackPanic.Stack is empty")
			} else if !strings.Contains(string(cp.Stack), c.stackFunc) {
				t.Errorf("CallbackPanic.Stack does not name %s:\n%s", c.stackFunc, cp.Stack)
			}
			wantFirst := fmt.Sprintf("core: action: panicked: %s", c.value)
			if c.module != "" {
				wantFirst = fmt.Sprintf("core: module %q %s: panicked: %s", c.module, c.callback, c.value)
			}
			if !strings.HasPrefix(err.Error(), wantFirst+"\n") {
				t.Errorf("error text %q does not start with %q followed by the stack", err.Error(), wantFirst)
			}
			if !strings.Contains(err.Error(), c.value) {
				t.Errorf("error text %q does not contain the panic value %q", err.Error(), c.value)
			}
			if !strings.Contains(err.Error(), c.stackFunc) {
				t.Errorf("error text does not carry the stack naming %s", c.stackFunc)
			}
			wantEvents := strings.Split(c.events, ",")
			if got := p.snapshot(); !slices.Equal(got, wantEvents) {
				t.Errorf("rollback ran %v, want %v", got, wantEvents)
			}
		})
	}
}

// TestRunReportsAStartPanicAsAnError checks that Run returns a module's Start panic as an error
// instead of letting it escape or waiting for cancellation.
func TestRunReportsAStartPanicAsAnError(t *testing.T) {
	p := &probe{}
	reg := core.New()
	m := recordingModule(p, "z-panicker")
	m.Start = panickedStart
	register(reg, m)

	err := callWithoutEscape(t, func() error { return reg.Run(t.Context()) })

	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("Run returned %v, want an error matching ErrCallbackPanicked", err)
	}
	var cp *core.CallbackPanic
	if !errors.As(err, &cp) {
		t.Fatalf("Run returned %v, want a *CallbackPanic", err)
	}
	if cp.Module != "z-panicker" || cp.Callback != "Start" || cp.Value != startPanicValue {
		t.Errorf("CallbackPanic = %+v, want module z-panicker, callback Start, value %v", cp, startPanicValue)
	}
	if !strings.Contains(string(cp.Stack), "panickedStart") {
		t.Errorf("CallbackPanic.Stack does not name panickedStart:\n%s", cp.Stack)
	}
	want := []string{"stop z-panicker", "close z-panicker"}
	if got := p.snapshot(); !slices.Equal(got, want) {
		t.Errorf("rollback ran %v, want %v", got, want)
	}
}

// TestAStopPanicIsAggregatedAndTheRestOfRollbackRuns checks that a Stop panic after a successful
// action is reported as a *CallbackPanic while the remaining Stop calls and every Close still run.
func TestAStopPanicIsAggregatedAndTheRestOfRollbackRuns(t *testing.T) {
	p := &probe{}
	reg := core.New()
	earlier := recordingModule(p, "earlier")
	panicking := recordingModule(p, "z-panicker")
	panicking.Stop = panickedStop
	register(reg, earlier, panicking)

	err := driveWithoutEscape(t, reg, core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"earlier", "z-panicker"},
		Action:       func(context.Context, *core.Registry) error { return nil },
	})

	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("Drive returned %v, want an error matching ErrCallbackPanicked", err)
	}
	var cp *core.CallbackPanic
	if !errors.As(err, &cp) {
		t.Fatalf("Drive returned %v, want a *CallbackPanic", err)
	}
	if cp.Module != "z-panicker" || cp.Callback != "Stop" || cp.Value != stopPanicValue {
		t.Errorf("CallbackPanic = %+v, want module z-panicker, callback Stop, value %v", cp, stopPanicValue)
	}
	if !strings.Contains(string(cp.Stack), "panickedStop") {
		t.Errorf("CallbackPanic.Stack does not name panickedStop:\n%s", cp.Stack)
	}
	firstLine, _, _ := strings.Cut(err.Error(), "\n")
	wantFirst := fmt.Sprintf("core: module %q Stop: panicked: %s", "z-panicker", stopPanicValue)
	if firstLine != wantFirst {
		t.Errorf("error first line = %q, want %q", firstLine, wantFirst)
	}
	want := []string{"stop earlier", "close z-panicker", "close earlier"}
	if got := p.snapshot(); !slices.Equal(got, want) {
		t.Errorf("rollback ran %v, want %v", got, want)
	}
}

// TestAClosePanicIsAggregatedAndTheRestOfRollbackRuns checks that a Close panic is reported as a
// *CallbackPanic while the remaining Close calls still run.
func TestAClosePanicIsAggregatedAndTheRestOfRollbackRuns(t *testing.T) {
	p := &probe{}
	reg := core.New()
	earlier := recordingModule(p, "earlier")
	panicking := recordingModule(p, "z-panicker")
	panicking.Close = panickedClose
	register(reg, earlier, panicking)

	err := driveWithoutEscape(t, reg, core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"earlier", "z-panicker"},
		Action:       func(context.Context, *core.Registry) error { return nil },
	})

	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("Drive returned %v, want an error matching ErrCallbackPanicked", err)
	}
	var cp *core.CallbackPanic
	if !errors.As(err, &cp) {
		t.Fatalf("Drive returned %v, want a *CallbackPanic", err)
	}
	if cp.Module != "z-panicker" || cp.Callback != "Close" || cp.Value != closePanicValue {
		t.Errorf("CallbackPanic = %+v, want module z-panicker, callback Close, value %v", cp, closePanicValue)
	}
	if !strings.Contains(string(cp.Stack), "panickedClose") {
		t.Errorf("CallbackPanic.Stack does not name panickedClose:\n%s", cp.Stack)
	}
	firstLine, _, _ := strings.Cut(err.Error(), "\n")
	wantFirst := fmt.Sprintf("core: module %q Close: panicked: %s", "z-panicker", closePanicValue)
	if firstLine != wantFirst {
		t.Errorf("error first line = %q, want %q", firstLine, wantFirst)
	}
	want := []string{"stop z-panicker", "stop earlier", "close earlier"}
	if got := p.snapshot(); !slices.Equal(got, want) {
		t.Errorf("rollback ran %v, want %v", got, want)
	}
}

// TestAStartPanicWithAStopPanicKeepsBothAndClosesEveryModule checks that a panic during the
// rollback started by another panic is recovered too, with the primary panic kept first.
func TestAStartPanicWithAStopPanicKeepsBothAndClosesEveryModule(t *testing.T) {
	p := &probe{}
	reg := core.New()
	earlier := recordingModule(p, "earlier")
	panicking := recordingModule(p, "z-panicker")
	panicking.Start = panickedStart
	panicking.Stop = panickedStop
	register(reg, earlier, panicking)

	err := driveWithoutEscape(t, reg, core.Drive{
		Depth:        core.StageStart,
		Participants: []string{"earlier", "z-panicker"},
	})

	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("Drive returned %v, want an error matching ErrCallbackPanicked", err)
	}
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		t.Fatalf("Drive returned %v, want the joined error of both panics", err)
	}
	var panics []*core.CallbackPanic
	for _, e := range joined.Unwrap() {
		if cp, ok := errors.AsType[*core.CallbackPanic](e); ok {
			panics = append(panics, cp)
		}
	}
	if len(panics) != 2 {
		t.Fatalf("Drive returned %d callback panics, want 2: %v", len(panics), err)
	}
	if panics[0].Module != "z-panicker" || panics[0].Callback != "Start" || panics[0].Value != startPanicValue {
		t.Errorf("first callback panic is %+v, want z-panicker Start %v", panics[0], startPanicValue)
	}
	if panics[1].Module != "z-panicker" || panics[1].Callback != "Stop" || panics[1].Value != stopPanicValue {
		t.Errorf("second callback panic is %+v, want z-panicker Stop %v", panics[1], stopPanicValue)
	}
	wantPrefix := fmt.Sprintf("core: module %q Start: panicked: %s\n", "z-panicker", startPanicValue)
	if !strings.HasPrefix(err.Error(), wantPrefix) {
		t.Errorf("error text %q does not start with the Start panic", err.Error())
	}
	want := []string{"stop earlier", "close z-panicker", "close earlier"}
	if got := p.snapshot(); !slices.Equal(got, want) {
		t.Errorf("rollback ran %v, want %v", got, want)
	}
}

// TestACanceledPanicValueStaysOutOfTheErrorChain checks that a panic whose value is
// context.Canceled is not matched by errors.Is and is read through CallbackPanic.Value.
func TestACanceledPanicValueStaysOutOfTheErrorChain(t *testing.T) {
	p := &probe{}
	reg := core.New()
	m := recordingModule(p, "canceling")
	m.Start = panickedCanceled
	register(reg, m)

	err := driveWithoutEscape(t, reg, core.Drive{Depth: core.StageStart, Participants: []string{"canceling"}})

	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("Drive returned %v, want an error matching ErrCallbackPanicked", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatal("Drive returned an error matching context.Canceled for a panic whose value is context.Canceled")
	}
	var cp *core.CallbackPanic
	if !errors.As(err, &cp) {
		t.Fatalf("Drive returned %v, want a *CallbackPanic", err)
	}
	value, ok := cp.Value.(error)
	if !ok || !errors.Is(value, context.Canceled) {
		t.Errorf("CallbackPanic.Value = %#v, want context.Canceled", cp.Value)
	}
}

// nilPanicChild marks the copy of the test binary that starts under GODEBUG=panicnil=1.
const nilPanicChild = "SPEED_CORE_NILPANIC_CHILD"

// TestAPanicWithNilValueIsReportedAsACallbackPanic checks that panic(nil) is reported as a
// *CallbackPanic under the default GODEBUG and under GODEBUG=panicnil=1, where recover returns nil.
func TestAPanicWithNilValueIsReportedAsACallbackPanic(t *testing.T) {
	if os.Getenv(nilPanicChild) == "" {
		err := drivePanicNil(t)
		var cp *core.CallbackPanic
		if !errors.As(err, &cp) {
			t.Fatalf("Drive returned %v, want a *CallbackPanic", err)
		}
		if _, ok := cp.Value.(*runtime.PanicNilError); !ok {
			t.Errorf("CallbackPanic.Value = %#v, want a *runtime.PanicNilError under the default GODEBUG", cp.Value)
		}

		child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
		child.Env = append(os.Environ(), nilPanicChild+"=1", "GODEBUG=panicnil=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("the case failed under GODEBUG=panicnil=1: %v\n%s", err, out)
		}
		return
	}

	err := drivePanicNil(t)
	if !errors.Is(err, core.ErrCallbackPanicked) {
		t.Fatalf("Drive returned %v, want an error matching ErrCallbackPanicked", err)
	}
	var cp *core.CallbackPanic
	if !errors.As(err, &cp) {
		t.Fatalf("Drive returned %v, want a *CallbackPanic", err)
	}
	if cp.Value != nil {
		t.Errorf("CallbackPanic.Value = %#v, want nil under GODEBUG=panicnil=1", cp.Value)
	}
	if cp.Module != "z-panicker" || cp.Callback != "Start" {
		t.Errorf("CallbackPanic = %+v, want module z-panicker and callback Start", cp)
	}
}

func drivePanicNil(t *testing.T) error {
	t.Helper()
	p := &probe{}
	reg := core.New()
	m := recordingModule(p, "z-panicker")
	m.Start = panickedNil
	register(reg, m)

	err := driveWithoutEscape(t, reg, core.Drive{Depth: core.StageStart, Participants: []string{"z-panicker"}})
	want := []string{"stop z-panicker", "close z-panicker"}
	if got := p.snapshot(); !slices.Equal(got, want) {
		t.Errorf("rollback ran %v, want %v", got, want)
	}
	return err
}
