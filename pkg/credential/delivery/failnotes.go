package delivery

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// The reasons a failed Keys or Sign call of the ssh-agent convention is logged
// and audited with.
const (
	reasonUnavailable = "unavailable"
	reasonUpstream    = "upstream"
	reasonError       = "error"
	reasonCanceled    = "canceled"
)

// The operations whose failure the ssh-agent convention logs.
const (
	agentOpList = "list"
	agentOpKeys = "keys"
	agentOpSign = "sign"
)

const (
	// failNoteQuiet is how long a logged failure keeps the same failure
	// unlogged.
	failNoteQuiet = time.Hour
	// failNotesLimit is the most failures failNotes keeps at once.
	failNotesLimit = 4096
)

// reasonOf names why a Keys or Sign call made under ctx failed with err. An
// ended ctx is canceled whatever err wraps.
func reasonOf(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return reasonCanceled
	case errors.Is(err, credential.ErrUnavailable):
		return reasonUnavailable
	case errors.Is(err, credential.ErrUpstream):
		return reasonUpstream
	default:
		return reasonError
	}
}

// noteKey names the failures failNotes keeps one entry for.
type noteKey struct {
	kind, environmentID, alias, op string
}

// note is the reason and the instant of the last failure that was logged.
type note struct {
	reason string
	at     time.Time
}

// failNotes remembers the failures logged within the last failNoteQuiet, at
// most failNotesLimit of them. The zero value is empty and ready; it is safe
// for concurrent use.
type failNotes struct {
	mu sync.Mutex
	m  map[noteKey]note
}

// allow reports whether a failure of k for reason at now is to be logged, and
// records it when it is: it is not when the last one logged for k had the same
// reason and is less than failNoteQuiet old. A new k first drops the entries
// that old, then empties the table when it is full.
func (f *failNotes) allow(k noteKey, reason string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	last, ok := f.m[k]
	if ok && last.reason == reason && now.Sub(last.at) < failNoteQuiet {
		return false
	}
	if !ok {
		maps.DeleteFunc(f.m, func(_ noteKey, n note) bool { return now.Sub(n.at) >= failNoteQuiet })
		if f.m == nil || len(f.m) >= failNotesLimit {
			f.m = map[noteKey]note{}
		}
	}
	f.m[k] = note{reason: reason, at: now}
	return true
}

// clear forgets k, so that its next failure is logged.
func (f *failNotes) clear(k noteKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, k)
}
