package delivery

import "errors"

// The sentinels of this package. Callers match them with errors.Is.
var (
	// ErrInvalidPlan means the plan is invalid.
	ErrInvalidPlan = errors.New("delivery: invalid plan")
	// ErrUnsupported means the assembly or the environment lacks a feature
	// this call needs.
	ErrUnsupported = errors.New("delivery: unsupported")
	// ErrNotFound means the environment has no plan or no longer exists.
	ErrNotFound = errors.New("delivery: not found")

	// ErrNotRunning is returned by a Carrier: the environment exists but
	// cannot be written now; wait for it to recover.
	ErrNotRunning = errors.New("delivery: not running")
	// ErrBusy is returned by a Carrier: the environment is occupied by
	// another operation or temporarily unavailable; retry later.
	ErrBusy = errors.New("delivery: busy")
	// ErrGone is returned by a Carrier: the environment no longer exists.
	ErrGone = errors.New("delivery: gone")
)
