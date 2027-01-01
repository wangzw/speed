package loop

import (
	"context"
	"sync"
)

// Sequence is an in-process counter that goroutines wait on to learn that
// something changed. Its value lives in memory only and starts at 0; the zero
// value is ready for use. It is safe for concurrent use and must not be copied
// after first use.
type Sequence struct {
	mu      sync.Mutex
	value   uint64
	changed chan struct{}
}

// Bump raises the sequence by one and releases every Wait blocked below the new
// value. It does not wait for the released goroutines.
func (s *Sequence) Bump() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value++
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

// Current returns the sequence's value: the number of Bump calls so far.
func (s *Sequence) Current() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value
}

// Wait blocks until the sequence is above seen or ctx ends. It returns the
// value it found above seen and a nil error, at once when the sequence is
// already above seen, even when ctx has ended; only when ctx ends with the
// sequence still not above seen does it return 0 and ctx.Err(), unwrapped. A
// seen taken from Current or an earlier Wait misses no Bump made after it.
func (s *Sequence) Wait(ctx context.Context, seen uint64) (uint64, error) {
	for {
		s.mu.Lock()
		if s.value > seen {
			v := s.value
			s.mu.Unlock()
			return v, nil
		}
		if s.changed == nil {
			s.changed = make(chan struct{})
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			if v := s.Current(); v > seen {
				return v, nil
			}
			return 0, ctx.Err()
		}
	}
}
