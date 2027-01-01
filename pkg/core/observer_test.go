package core_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

const observerPanicValue = "observer-panic-value"

var (
	errObservedInit = errors.New("init refused")
	allPhases       = []core.Phase{
		core.PhasePrepare, core.PhaseNew, core.PhaseMigrate, core.PhaseInit,
		core.PhaseStart, core.PhaseServe, core.PhaseStop, core.PhaseClose,
	}
)

type laterCallback = func(context.Context, *core.Registry, any) error

// recording is a callback that records what into p and returns err.
func recording(p *probe, what string, err error) laterCallback {
	return func(context.Context, *core.Registry, any) error {
		p.record("%s", what)
		return err
	}
}

// observedModule declares only the given phases' callbacks, each recording "<phase> <name>" into p.
func observedModule(p *probe, name string, phases ...core.Phase) core.Module {
	m := core.Module{Name: name}
	for _, phase := range phases {
		call := recording(p, phase.String()+" "+name, nil)
		switch phase {
		case core.PhasePrepare:
			m.Prepare = func(ctx context.Context, reg *core.Registry) (core.Enablement, error) {
				return core.Enablement{}, call(ctx, reg, nil)
			}
		case core.PhaseNew:
			m.New = func(ctx context.Context, reg *core.Registry) (any, error) {
				return &box{id: name}, call(ctx, reg, nil)
			}
		case core.PhaseMigrate:
			m.Migrate = call
		case core.PhaseInit:
			m.Init = call
		case core.PhaseStart:
			m.Start = call
		case core.PhaseServe:
			m.Serve = call
		case core.PhaseStop:
			m.Stop = call
		case core.PhaseClose:
			m.Close = call
		}
	}
	return m
}

func eventLine(e core.PhaseEvent) string {
	edge := "begin "
	if e.Done {
		edge = "end "
	}
	return edge + e.Phase.String() + " " + e.Module
}

// phaseWatch records each event into p next to the callbacks' records and keeps it; it looks the
// module up in reg when set, sleeps delay on Start events and panics on the event panicOn names.
// The drive appends to events on its goroutine; a case reads them once the drive has returned.
type phaseWatch struct {
	p       *probe
	reg     *core.Registry
	panicOn string
	delay   time.Duration
	events  []core.PhaseEvent
}

func (w *phaseWatch) observe(e core.PhaseEvent) {
	w.events = append(w.events, e)
	w.p.record("%s", eventLine(e))
	if w.reg != nil {
		if _, ok := w.reg.Lookup(e.Module); !ok {
			w.p.record("lookup of %s failed", e.Module)
		}
	}
	if e.Phase == core.PhaseStart {
		time.Sleep(w.delay)
	}
	if eventLine(e) == w.panicOn {
		panic(observerPanicValue)
	}
}

func (w *phaseWatch) find(t *testing.T, line string) core.PhaseEvent {
	t.Helper()
	for _, e := range w.events {
		if eventLine(e) == line {
			return e
		}
	}
	t.Fatalf("no event %q was observed; recorded %v", line, w.p.snapshot())
	return core.PhaseEvent{}
}

// watched registers mods on a fresh registry and hands it a phaseWatch recording into p.
func watched(p *probe, panicOn string, mods ...core.Module) (*core.Registry, *phaseWatch) {
	reg := core.New()
	register(reg, mods...)
	w := &phaseWatch{p: p, panicOn: panicOn}
	reg.ObservePhases(w.observe)
	return reg, w
}

// assertBracketed checks each callback record sits between its own begin and end; the action's, bare.
func assertBracketed(t *testing.T, p *probe) {
	t.Helper()
	var want []string
	for _, r := range p.snapshot() {
		switch {
		case strings.HasPrefix(r, "begin "), strings.HasPrefix(r, "end "):
		case r == "action":
			want = append(want, r)
		default:
			want = append(want, "begin "+r, r, "end "+r)
		}
	}
	if got := p.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("observed\n\t%s\nwant each callback between its own begin and end events\n\t%s",
			strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
}

func assertCalls(t *testing.T, p *probe, called, skipped []string) {
	t.Helper()
	for i, event := range append(slices.Clone(called), skipped...) {
		if want := i < len(called); p.has(event) != want {
			t.Errorf("%q called: %v, want %v; recorded %v", event, !want, want, p.snapshot())
		}
	}
}

func firstLine(err error) string {
	line, _, _ := strings.Cut(fmt.Sprint(err), "\n")
	return line
}

// TestTheObserverBracketsEveryCallbackTheDriveMakes checks Drive with an action and Run.
func TestTheObserverBracketsEveryCallbackTheDriveMakes(t *testing.T) {
	for _, entry := range []string{"Drive", "Run"} {
		t.Run(entry, func(t *testing.T) {
			p := &probe{}
			reg, w := watched(p, "", observedModule(p, "a", allPhases...),
				observedModule(p, "b", core.PhaseNew, core.PhaseInit, core.PhaseStop, core.PhaseClose),
				observedModule(p, "s", core.PhasePrepare, core.PhaseNew, core.PhaseStop, core.PhaseClose))
			w.reg = reg
			reg.Supply(&box{id: "s"}, "s")
			action := func(context.Context, *core.Registry) error {
				p.record("action")
				return nil
			}
			drive := func() error {
				return driveToEnd(t, reg, core.Drive{Depth: core.StageServe, Participants: []string{"a", "b"}, Action: action})
			}
			if entry == "Run" {
				drive = func() error { return runUntilServed(t, reg, p, "Serve a") }
			}
			if err := drive(); err != nil {
				t.Fatalf("the drive returned %v", err)
			}
			assertCalls(t, p, []string{"Prepare a", "New a", "Migrate a", "Serve a", "Init b", "Stop s", "Close s"},
				[]string{"Prepare s", "New s"})
			assertBracketed(t, p)
			for _, e := range w.events {
				if !e.Done && (e.Elapsed != 0 || e.Err != nil) {
					t.Errorf("the begin event %q carries elapsed %v and error %v, want neither",
						eventLine(e), e.Elapsed, e.Err)
				}
			}
		})
	}
}

// TestTheEndEventCarriesWhatTheCallbackReturnedUnwrapped covers returned errors, a panic and rollback.
func TestTheEndEventCarriesWhatTheCallbackReturnedUnwrapped(t *testing.T) {
	p := &probe{}
	a := observedModule(p, "a", core.PhaseNew)
	a.Stop = recording(p, "Stop a", errors.New("stop refused"))
	a.Close = func(context.Context, *core.Registry, any) error {
		p.record("Close a")
		panic(closePanicValue)
	}
	b := observedModule(p, "b", core.PhaseNew)
	b.Init = recording(p, "Init b", errObservedInit)
	reg, w := watched(p, "", a, b)
	err := driveToEnd(t, reg, core.Drive{Depth: core.StageInit, Participants: []string{"a", "b"}})
	if !errors.Is(err, errObservedInit) || !strings.HasPrefix(err.Error(), `core: module "b" Init: init refused`) {
		t.Fatalf("the drive returned %v, want the wrapped Init failure first", err)
	}
	assertBracketed(t, p)
	assertCalls(t, p, []string{"Stop a", "Close a"}, nil)
	for line, want := range map[string]string{"end New a": "<nil>", "end Init b": "init refused", "end Stop a": "stop refused"} {
		if e := w.find(t, line); fmt.Sprint(e.Err) != want {
			t.Errorf("the event %q carries %v, want the callback's own %s, unwrapped", line, e.Err, want)
		}
	}
	var fromEvent, fromDrive *core.CallbackPanic
	if e := w.find(t, "end Close a"); !errors.As(e.Err, &fromEvent) || fromEvent.Module != "a" || fromEvent.Callback != "Close" {
		t.Fatalf("the end event of a panicking Close carries %v, want its *CallbackPanic", e.Err)
	}
	if !errors.As(err, &fromDrive) || fromDrive != fromEvent {
		t.Errorf("the drive returned %v, want the same *CallbackPanic the end event carried", err)
	}
}

// TestElapsedCoversTheCallbackAndNotTheObserver checks both bounds of Elapsed.
func TestElapsedCoversTheCallbackAndNotTheObserver(t *testing.T) {
	const slept, observerDelay = 20 * time.Millisecond, 300 * time.Millisecond
	p := &probe{}
	timed := observedModule(p, "timed", core.PhaseNew, core.PhaseStart)
	timed.Init = func(context.Context, *core.Registry, any) error {
		p.record("Init timed")
		time.Sleep(slept)
		return nil
	}
	reg, w := watched(p, "", timed)
	w.delay = observerDelay
	if err := driveToEnd(t, reg, core.Drive{Depth: core.StageStart, Participants: []string{"timed"}}); err != nil {
		t.Fatalf("the drive returned %v", err)
	}
	if e := w.find(t, "end Init timed"); e.Elapsed < slept {
		t.Errorf("Init slept %v, and its end event reports %v", slept, e.Elapsed)
	}
	bound := coretest.DeclaredAgainst(t, 0, 50*time.Millisecond, observerDelay)
	if e := w.find(t, "end Start timed"); e.Elapsed >= bound {
		t.Errorf("Start returned at once and its end event reports %v, at least %v: the observer's %v "+
			"on the begin event was counted", e.Elapsed, bound, observerDelay)
	}
}

// TestTheRegistrysOwnStepsEmitNoEvent covers a failing delivery check and dependency resolution.
func TestTheRegistrysOwnStepsEmitNoEvent(t *testing.T) {
	cases := []struct {
		name, module, last string
		phases             []core.Phase
		provides           bool
		want               error
	}{
		{"delivery check", "d", "New d", []core.Phase{core.PhaseNew, core.PhaseStop, core.PhaseClose}, true, core.ErrUndeliveredCapability},
		{"dependency resolution", "m", "Prepare m", []core.Phase{core.PhasePrepare, core.PhaseNew}, false, core.ErrMissingProvider},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &probe{}
			m := observedModule(p, c.module, c.phases...)
			if c.provides {
				m.Provides = []core.Provision{{Token: (*Reader)(nil)}}
			} else {
				m.Requires = []core.Requirement{{Token: (*Reader)(nil)}}
			}
			reg, w := watched(p, "", m)
			err := driveToEnd(t, reg, core.Drive{Depth: core.StageNew, Participants: []string{c.module}})
			if !errors.Is(err, c.want) {
				t.Fatalf("the drive returned %v, want %v", err, c.want)
			}
			assertCalls(t, p, []string{c.last}, nil)
			assertBracketed(t, p)
			if e := w.find(t, "end "+c.last); e.Err != nil {
				t.Errorf("the end event of %s carries %v, want the nil the callback returned", c.last, e.Err)
			}
		})
	}
}

// TestObservePhasesRefusesMisuse covers each panic and that a refused call changes nothing.
func TestObservePhasesRefusesMisuse(t *testing.T) {
	cases := []struct {
		name                   string
		firstBefore, thenDrive bool
		misuse                 func(*testing.T, *core.Registry, *phaseWatch) string
		mentions               []string
	}{
		{"second observer", true, true, func(t *testing.T, reg *core.Registry, second *phaseWatch) string {
			return recoverMessage(t, func() { reg.ObservePhases(second.observe) })
		}, []string{"already has one, from " + testSite, "one observer", "every consumer"}},
		{"after the drive returned", false, false, func(t *testing.T, reg *core.Registry, second *phaseWatch) string {
			if err := driveToEnd(t, reg, core.Drive{}); err != nil {
				t.Fatalf("the drive returned %v", err)
			}
			return recoverMessage(t, func() { reg.ObservePhases(second.observe) })
		}, []string{"after the drive started", "before the drive"}},
		{"from a callback", false, false, func(t *testing.T, reg *core.Registry, second *phaseWatch) string {
			reg.Register(core.Module{Name: "late", Init: func(_ context.Context, reg *core.Registry, _ any) error {
				reg.ObservePhases(second.observe)
				return nil
			}})
			var p *core.CallbackPanic
			err := driveToEnd(t, reg, core.Drive{Depth: core.StageInit, Participants: []string{"late"}})
			if !errors.As(err, &p) || p.Module != "late" || p.Callback != "Init" {
				t.Fatalf("the drive returned %v, want Init's *CallbackPanic", err)
			}
			return fmt.Sprint(p.Value)
		}, []string{"after the drive started"}},
		{"nil observer", false, true, func(t *testing.T, reg *core.Registry, _ *phaseWatch) string {
			return recoverMessage(t, func() { reg.ObservePhases(nil) })
		}, []string{"nil observer"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &probe{}
			reg := core.New()
			register(reg, observedModule(p, "a", core.PhaseNew))
			first, second := &phaseWatch{p: p}, &phaseWatch{p: &probe{}}
			if c.firstBefore {
				reg.ObservePhases(first.observe)
			}
			msg := c.misuse(t, reg, second)
			assertMentions(t, msg, append([]string{"ObservePhases from " + testSite}, c.mentions...)...)
			if !c.thenDrive {
				return
			}
			if !c.firstBefore {
				reg.ObservePhases(first.observe)
			}
			if err := driveToEnd(t, reg, core.Drive{Depth: core.StageNew, Participants: []string{"a"}}); err != nil {
				t.Fatalf("the drive returned %v", err)
			}
			if len(first.events) == 0 || len(second.events) != 0 {
				t.Errorf("the observer in effect saw %d events and the refused one %d, want the first alone",
					len(first.events), len(second.events))
			}
		})
	}
}

// TestAnObserverPanicFailsTheDriveAndIsNotCalledAgain covers each event an observer can panic on.
func TestAnObserverPanicFailsTheDriveAndIsNotCalledAgain(t *testing.T) {
	const observerLine = "core: phase observer: panicked: " + observerPanicValue
	rolledBack := []string{"Stop b", "Stop a", "Close b", "Close a"}
	cases := []struct {
		name, panicOn, firstLine string
		failInit                 bool
		called, skipped          []string
	}{
		{"begin event of a forward callback", "begin Init b", observerLine, false, append([]string{"Init a"}, rolledBack...), []string{"Init b"}},
		{"end event of New", "end New a", observerLine, false, []string{"New a", "Stop a", "Close a"}, []string{"New b", "Stop b", "Close b"}},
		{"end event of a failed callback", "end Init b", `core: module "b" Init: init refused`, true, append([]string{"Init b"}, rolledBack...), nil},
		{"begin event of Stop", "begin Stop b", observerLine, false, append([]string{"Init b"}, rolledBack...), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &probe{}
			phases := []core.Phase{core.PhaseNew, core.PhaseInit, core.PhaseStop, core.PhaseClose}
			b := observedModule(p, "b", phases...)
			if c.failInit {
				b.Init = recording(p, "Init b", errObservedInit)
			}
			reg, w := watched(p, c.panicOn, observedModule(p, "a", phases...), b)
			err := driveWithoutEscape(t, reg, core.Drive{Depth: core.StageInit, Participants: []string{"a", "b"}})
			var cp *core.CallbackPanic
			if !errors.As(err, &cp) || cp.Module != "" || cp.Callback != "PhaseObserver" ||
				!errors.Is(err, core.ErrCallbackPanicked) || !strings.Contains(err.Error(), observerLine) {
				t.Fatalf("the drive returned %v, want the observer's *CallbackPanic matching ErrCallbackPanicked", err)
			}
			if got := firstLine(err); got != c.firstLine {
				t.Errorf("the drive's error begins %q, want %q", got, c.firstLine)
			}
			if c.failInit && !errors.Is(err, errObservedInit) {
				t.Errorf("the drive's error %v lost Init's failure", err)
			}
			assertCalls(t, p, c.called, c.skipped)
			if got := eventLine(w.events[len(w.events)-1]); got != c.panicOn {
				t.Errorf("the observer was called after it panicked on %q; its last event is %q", c.panicOn, got)
			}
		})
	}
}

// TestAnObserverDoesNotChangeWhatTheDriveDoes compares the calls and the error with and without one.
func TestAnObserverDoesNotChangeWhatTheDriveDoes(t *testing.T) {
	drive := func(observe bool) ([]string, string) {
		p := &probe{}
		b := observedModule(p, "b", allPhases...)
		b.Start = recording(p, "Start b", errors.New("start refused"))
		reg := core.New()
		register(reg, observedModule(p, "a", allPhases...), b)
		if observe {
			reg.ObservePhases((&phaseWatch{p: &probe{}}).observe)
		}
		err := driveToEnd(t, reg, core.Drive{Depth: core.StageServe, Participants: []string{"a", "b"}})
		if err == nil {
			t.Fatal("the drive succeeded past a failing Start")
		}
		return p.snapshot(), err.Error()
	}
	without, withoutErr := drive(false)
	with, withErr := drive(true)
	if !slices.Equal(with, without) || withErr != withoutErr {
		t.Errorf("with an observer the drive called %v and returned %q; without one it called %v and "+
			"returned %q", with, withErr, without, withoutErr)
	}
}

// TestPhaseValuesFollowTheStages checks each phase's value and name, and Stop refused as a depth.
func TestPhaseValuesFollowTheStages(t *testing.T) {
	cases := []struct {
		phase core.Phase
		stage core.Stage
		name  string
	}{
		{core.PhasePrepare, core.StagePrepare, "Prepare"},
		{core.PhaseNew, core.StageNew, "New"},
		{core.PhaseMigrate, core.StageMigrate, "Migrate"},
		{core.PhaseInit, core.StageInit, "Init"},
		{core.PhaseStart, core.StageStart, "Start"},
		{core.PhaseServe, core.StageServe, "Serve"},
		{core.PhaseStop, core.StageServe + 1, "Stop"},
		{core.PhaseClose, core.StageServe + 2, "Close"},
		{core.Phase(200), 200, "unknown"},
	}
	for _, c := range cases {
		if c.phase != core.Phase(c.stage) || c.phase.String() != c.name {
			t.Errorf("phase %d renders as %q, want Phase(%d) rendered as %q", c.phase, c.phase, c.stage, c.name)
		}
	}
	msg := recoverMessage(t, func() { _ = core.New().Drive(t.Context(), core.Drive{Depth: core.Stage(core.PhaseStop)}) })
	assertMentions(t, msg, "Stop and Close are not depths")
}

// TestCallbackPanicTextNamesTheActionAndTheObserver checks each first line, under an observer too.
func TestCallbackPanicTextNamesTheActionAndTheObserver(t *testing.T) {
	cases := []struct {
		panicked core.CallbackPanic
		first    string
	}{
		{core.CallbackPanic{Callback: "Action", Value: "v"}, "core: action: panicked: v"},
		{core.CallbackPanic{Callback: "PhaseObserver", Value: "v"}, "core: phase observer: panicked: v"},
		{core.CallbackPanic{Module: "m", Callback: "Start", Value: "v"}, `core: module "m" Start: panicked: v`},
	}
	for _, c := range cases {
		if got := firstLine(&c.panicked); got != c.first {
			t.Errorf("a *CallbackPanic for %q renders %q, want %q", c.panicked.Callback, got, c.first)
		}
	}
	p := &probe{}
	reg, _ := watched(p, "", observedModule(p, "a", core.PhaseNew))
	err := driveWithoutEscape(t, reg, core.Drive{Depth: core.StageNew, Participants: []string{"a"}, Action: panickedAction})
	if got, want := firstLine(err), "core: action: panicked: "+actionPanicValue; got != want {
		t.Errorf("an action panic under an observer begins %q, want %q", got, want)
	}
}
