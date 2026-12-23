// Package clock is the one place the authentication capability reads the time
// from, and it reads it in UTC.
//
// Every time that is written to a database, and every time that is bound as a
// query parameter, comes through here and is in UTC. SQLite stores a time as
// text in the zone it carries and compares it as a string, so a value in any
// other zone makes a comparison such as "has this session expired" come out
// wrong without any error; PostgreSQL's timestamptz is not affected, and the
// same rule applies to both. The local zone is not a safe default for the same
// reason: it is whatever the host machine says.
//
// A consumer that needs to be driven by a test takes a [Source] and reads the
// time through it rather than calling [Now] directly. A module takes the clock
// from the registry in New with clock.Of, which is the real clock when no
// provider is in the registry, and builds its Source with [From].
//
// A reading from here is a wall-clock instant for storing and for comparing
// against stored instants: converting to UTC drops the monotonic clock reading
// that the real clock carries. A time that is only compared in memory, such as
// a cache's lifetime or a back-off window, reads the same clock through
// [Source.Raw] without the conversion to UTC.
//
// The bounds on how long Stop or Close waits, durations measured only for a
// metric or a log record, outbound call deadlines and the time checks inside
// third-party libraries stay on the real clock.
package clock

import (
	"time"

	pkgclock "github.com/vislake/speed/pkg/clock"
)

// Now is the current time in UTC.
func Now() time.Time {
	return time.Now().UTC()
}

// UTC is t in UTC. The zero time is returned as it is, so a value that was
// never set stays recognisable by [time.Time.IsZero].
func UTC(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

// Source is a way of reading the time, for a consumer to hold and a test to
// replace. The zero value reads the system clock.
type Source func() time.Time

// Now is the time the source reads, in UTC. A source that answers in another
// zone still yields the same instant expressed in UTC.
func (s Source) Now() time.Time {
	if s == nil {
		return Now()
	}
	return UTC(s())
}

// Raw returns the source's reading without the conversion to UTC. A nil source
// reads the system clock.
func (s Source) Raw() func() time.Time {
	if s == nil {
		return time.Now
	}
	return (func() time.Time)(s)
}

// From returns a Source that reads c. A nil c reads the real clock.
func From(c pkgclock.Clock) Source {
	if c == nil {
		return nil
	}
	return c.Now
}
