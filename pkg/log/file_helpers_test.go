package log

import (
	"time"

	"github.com/vislake/speed/pkg/clock"
)

func newRotatingFile(path string, maxSize int64, maxFiles, maxAgeDays int,
	now func() time.Time, pruneInterval time.Duration,
) (*rotatingFile, error) {
	return newRotatingFileOnClock(path, maxSize, maxFiles, maxAgeDays, funcClock{now: now}, pruneInterval)
}

type funcClock struct{ now func() time.Time }

func (c funcClock) Now() time.Time { return c.now() }

func (c funcClock) NewTimer(d time.Duration) clock.Timer { return clock.Real().NewTimer(d) }

func (c funcClock) NewTicker(d time.Duration) clock.Ticker { return clock.Real().NewTicker(d) }

func (c funcClock) AfterFunc(d time.Duration, f func()) clock.Timer {
	return clock.Real().AfterFunc(d, f)
}
