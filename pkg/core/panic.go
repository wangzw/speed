package core

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// CallbackPanic reports a panic recovered from one lifecycle callback, the drive's action or the
// phase observer.
// It matches ErrCallbackPanicked through Unwrap, and errors.As yields it; the panic value is read
// from Value rather than through the error chain.
type CallbackPanic struct {
	// Module is the name the module registered under, empty for the action and the phase observer.
	Module string
	// Callback is the callback's name: Prepare, New, Migrate, Init, Start, Serve, Stop, Close,
	// Action, or PhaseObserver.
	Callback string
	// Value is the panic value recover returned.
	Value any
	// Stack is the stack taken where the panic was recovered, including the panicking frames.
	Stack []byte
}

const (
	actionCallback   = "Action"
	observerCallback = "PhaseObserver"
)

// Error returns a first line naming the module and callback, the action or the phase observer, and
// the panic value, followed by the recovered stack.
func (p *CallbackPanic) Error() string {
	var b strings.Builder
	switch p.Callback {
	case actionCallback:
		fmt.Fprintf(&b, "core: action: panicked: %v", p.Value)
	case observerCallback:
		fmt.Fprintf(&b, "core: phase observer: panicked: %v", p.Value)
	default:
		fmt.Fprintf(&b, "core: module %q %s: panicked: %v", p.Module, p.Callback, p.Value)
	}
	if len(p.Stack) > 0 {
		b.WriteByte('\n')
		b.Write(p.Stack)
	}
	return b.String()
}

// Unwrap returns ErrCallbackPanicked and nothing else.
func (p *CallbackPanic) Unwrap() error { return ErrCallbackPanicked }

// recoverCallback calls one callback on the driving goroutine and turns a panic into a
// *CallbackPanic. panicked reports that the call did not return normally, which also covers
// panic(nil) under GODEBUG=panicnil=1; runtime.Goexit cannot be recovered and still unwinds.
func recoverCallback(module, callback string, call func() error) (err error, panicked bool) {
	returned := false
	defer func() {
		if returned {
			return
		}
		err = &CallbackPanic{
			Module:   module,
			Callback: callback,
			Value:    recover(),
			Stack:    debug.Stack(),
		}
		panicked = true
	}()
	err = call()
	returned = true
	return err, false
}
