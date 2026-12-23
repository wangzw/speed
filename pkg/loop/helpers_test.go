package loop

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/quiesce/quiescetest"
)

func testStart() time.Time {
	return time.Date(2026, time.December, 23, 10, 0, 0, 0, time.UTC)
}

func newManualLoop(t *testing.T, run func(context.Context) error, opts Options) (*Loop, *clocktest.Manual) {
	t.Helper()
	m := clocktest.New(testStart())
	if opts.Name == "" {
		opts.Name = "test-loop"
	}
	opts.Clock = m
	return New(run, opts), m
}

func waitValue[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func assertNoValue[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("received %v, want %s", v, what)
	default:
	}
}

func assertPanics(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic")
		}
	}()
	f()
}

func settleLoop(t *testing.T, l *Loop) {
	t.Helper()
	reg := core.New()
	reg.Register(core.Module{
		Name:     "test-loop",
		Provides: []core.Provision{{Token: (*quiesce.Quiescer)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return l, nil },
	})
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"test-loop"},
		Action: func(ctx context.Context, reg *core.Registry) error {
			settleCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Second))
			defer cancel()
			return quiescetest.Settle(settleCtx, reg)
		},
	})
	if err != nil {
		t.Fatalf("settling the loop: %v", err)
	}
}

func requireDeadline(t *testing.T, m *clocktest.Manual, want time.Time) {
	t.Helper()
	got, ok := m.NextDeadline()
	if !ok || !got.Equal(want) {
		t.Fatalf("NextDeadline() = (%v, %v), want (%v, true)", got, ok, want)
	}
}

type capturedRecord struct {
	level   slog.Level
	message string
	attrs   map[string]slog.Value
}

type recordHandler struct {
	mu      sync.Mutex
	records []capturedRecord
}

func (h *recordHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]slog.Value)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedRecord{level: r.Level, message: r.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *recordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *recordHandler) WithGroup(string) slog.Handler { return h }

func (h *recordHandler) snapshot() []capturedRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.records)
}
