package core

import "errors"

var (
	// ErrMissingProvider reports that a required capability has no provider that can be taken up.
	ErrMissingProvider = errors.New("core: capability has no available provider")
	// ErrAmbiguousProvider reports that a single-valued lookup found more than one provider with an
	// instance.
	ErrAmbiguousProvider = errors.New("core: capability has more than one provider with an instance")
	// ErrExclusiveViolated reports that a capability kept more than one enabled provider through
	// resolution while at least one of them claims exclusivity.
	ErrExclusiveViolated = errors.New("core: exclusive capability has more than one enabled provider")
	// ErrDisabledWithoutReason reports a module that stated StateDisabled without saying why.
	ErrDisabledWithoutReason = errors.New("core: a module stated StateDisabled without a reason")
	// ErrDependencyCycle reports a cycle in the graph the Requires declarations form.
	ErrDependencyCycle = errors.New("core: module dependency graph has a cycle")
	// ErrUndeliveredCapability reports a module whose instance does not implement a capability it
	// declared in Provides, which includes a module with no New callback that the host supplied no
	// instance for.
	ErrUndeliveredCapability = errors.New("core: module did not deliver a declared capability")
	// ErrUnknownParticipant reports a name a drive was assembled from -- in its participating set, its
	// declaring set, or the closure either one expands to -- that no module registered under.
	ErrUnknownParticipant = errors.New("core: no module registered under this name. The " +
		"available set is decided by imports, so either the package that registers the " +
		"module is not imported by the host, or the name is not the one it registers under; " +
		"the registering package exports that name as a constant")
	// ErrCallbackPanicked reports a panic recovered from a lifecycle callback or from the drive's
	// action; the error carrying it is a *CallbackPanic.
	ErrCallbackPanicked = errors.New("core: a lifecycle callback panicked")
)
