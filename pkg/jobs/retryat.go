package jobs

import (
	"fmt"
	"time"
)

// RetryAtError asks the queue to run the job again no earlier than At without
// counting the execution as an attempt. A handler returns it through RetryAt,
// wrapped or not: the queue finds it with errors.As.
type RetryAtError struct {
	// At is the earliest time the job may run again.
	At time.Time
}

// Error reports the time the handler asked for, in RFC 3339.
func (e RetryAtError) Error() string {
	return fmt.Sprintf("jobs: the handler asked to run the job again at %s", e.At.Format(time.RFC3339))
}

// RetryAt returns the error a handler returns to have its job run again no
// earlier than t. The queue settles the execution back to pending, or to
// retrying when the job has failed before, due at t: Attempts, Error and the
// progress are kept, MaxRetries is neither spent nor compared, no backoff
// applies, no terminal event is published and a Result returned with it is
// discarded. A t in the past, or the zero time, makes the job due at once, so a
// handler that always returns one runs its job in a loop. The queue takes the
// delay until t when it settles and adds it to its own clock, so a skew between
// the two shifts when the job falls due. An execution past the job's Timeout is
// a failure even when its handler returns this, and a cancellation requested
// during the execution is observed at the next claim.
func RetryAt(t time.Time) error {
	return RetryAtError{At: t}
}
