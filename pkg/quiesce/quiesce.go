// Package quiesce defines the quiescence report a module with background work
// gives to tests. The design is docs/design/modules/design-quiesce.md.
package quiesce

// Quiescer reports whether a module with background work is quiescent.
// Quiescent is callable from any goroutine at any time after construction; it
// reads state only and never blocks on the work.
type Quiescer interface {
	// Quiescent reports whether the module is quiescent at the moment of the call.
	Quiescent() bool
}
