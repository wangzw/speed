package core

import (
	"errors"
	"fmt"
	"time"
)

// Phase names the stage a callback belongs to: the stages a drive can advance to, each equal to the
// Stage of the same name, followed by Stop and Close, which no drive takes as its depth.
type Phase uint8

const (
	// PhasePrepare is the phase of the Prepare callback.
	PhasePrepare = Phase(StagePrepare)
	// PhaseNew is the phase of the New callback.
	PhaseNew = Phase(StageNew)
	// PhaseMigrate is the phase of the Migrate callback.
	PhaseMigrate = Phase(StageMigrate)
	// PhaseInit is the phase of the Init callback.
	PhaseInit = Phase(StageInit)
	// PhaseStart is the phase of the Start callback.
	PhaseStart = Phase(StageStart)
	// PhaseServe is the phase of the Serve callback.
	PhaseServe = Phase(StageServe)
	// PhaseStop is the phase of the Stop callback, run at the end of every drive.
	PhaseStop = PhaseServe + 1
	// PhaseClose is the phase of the Close callback, run after every Stop has returned.
	PhaseClose = PhaseServe + 2
)

// String renders the phase the way the callback it belongs to is named.
func (p Phase) String() string {
	switch {
	case p <= PhaseServe:
		return Stage(p).String()
	case p == PhaseStop:
		return "Stop"
	case p == PhaseClose:
		return "Close"
	default:
		return "unknown"
	}
}

// PhaseEvent reports one callback call the drive makes for a module: once before the call and once
// after it.
type PhaseEvent struct {
	// Module is the name the module registered under.
	Module string
	// Phase is the stage the callback belongs to.
	Phase Phase
	// Done is false on the event before the call, and true once the callback has returned or its
	// panic has been recovered.
	Done bool
	// Elapsed is how long the callback ran, not counting the observer; zero before the call.
	Elapsed time.Duration
	// Err is what the callback returned, unwrapped, or the *CallbackPanic its panic became; nil
	// before the call.
	Err error
}

// ObservePhases hands the registry the one observer its drive calls, on the driving goroutine,
// before and after every callback it makes for a module.
// It panics when observer is nil, when the registry already has an observer, and once the drive
// has started. An observer that panics fails the drive and is not called again; every Stop and
// Close still runs.
func (r *Registry) ObservePhases(observer func(PhaseEvent)) {
	site := callerPackage(3)
	if observer == nil {
		panic(fmt.Sprintf("core: ObservePhases from %s was handed a nil observer. Pass the "+
			"function that receives the phase events, or leave ObservePhases uncalled to drive "+
			"without an observer", site))
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		panic(fmt.Sprintf("core: ObservePhases from %s was called after the drive started. The "+
			"drive takes its observer when it begins, so that the observer sees every callback "+
			"from the first Prepare on; hand it over before the drive, that is before Run, Drive "+
			"or the command tree's Execute", site))
	}
	if r.observer != nil {
		panic(fmt.Sprintf("core: ObservePhases from %s hands the registry a second observer, and "+
			"it already has one, from %s. A registry takes one observer: have that one function "+
			"hand each event to every consumer that needs it", site, r.observerSite))
	}
	r.observer = observer
	r.observerSite = site
}

func (r *Registry) notify(e PhaseEvent) error {
	observe := r.watching
	if observe == nil {
		return nil
	}
	err, panicked := recoverCallback("", observerCallback, func() error {
		observe(e)
		return nil
	})
	if panicked {
		r.watching = nil
	}
	return err
}

type observedCall struct {
	// ran is false when the observer panicked on the begin event of a forward callback, which
	// then does not run.
	ran      bool
	err      error
	panicked bool
	// observer is the *CallbackPanic of an observer that panicked on either event.
	observer error
}

// callObserved makes one module callback between the observer's begin and end events, timing the
// callback alone. A forward callback does not run once the observer panics on its begin event;
// Stop and Close run regardless.
func (r *Registry) callObserved(module string, phase Phase, call func() error) observedCall {
	var c observedCall
	c.observer = r.notify(PhaseEvent{Module: module, Phase: phase})
	if c.observer != nil && phase < PhaseStop {
		return c
	}

	begun := time.Now()
	c.err, c.panicked = recoverCallback(module, phase.String(), call)
	c.ran = true
	elapsed := time.Since(begun)
	if err := r.notify(PhaseEvent{
		Module: module, Phase: phase, Done: true, Elapsed: elapsed, Err: c.err,
	}); err != nil {
		c.observer = err
	}
	return c
}

func (c observedCall) failure(module string, phase Phase) error {
	var own error
	switch {
	case c.panicked:
		own = c.err
	case c.err != nil:
		own = fmt.Errorf("core: module %q %s: %w", module, phase, c.err)
	}
	switch {
	case own == nil:
		return c.observer
	case c.observer == nil:
		return own
	default:
		return errors.Join(own, c.observer)
	}
}
