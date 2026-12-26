package quiescetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/quiesce"
)

type staticQuiescer struct {
	quiescent atomic.Bool
}

func newStaticQuiescer(quiescent bool) *staticQuiescer {
	p := &staticQuiescer{}
	p.quiescent.Store(quiescent)
	return p
}

func (p *staticQuiescer) Quiescent() bool { return p.quiescent.Load() }

type alternatingQuiescer struct {
	calls atomic.Int64
}

func (p *alternatingQuiescer) Quiescent() bool {
	return p.calls.Add(1)%2 == 0
}

type switchableQuiescer struct {
	quiescent        atomic.Bool
	busyAnswers      atomic.Int64
	quiescentAnswers atomic.Int64
	once             sync.Once
	firstCall        chan struct{}
}

func newSwitchableQuiescer() *switchableQuiescer {
	return &switchableQuiescer{firstCall: make(chan struct{})}
}

func (p *switchableQuiescer) Quiescent() bool {
	// Read before releasing the switch, so the first answer is always busy.
	q := p.quiescent.Load()
	p.once.Do(func() { close(p.firstCall) })
	if q {
		p.quiescentAnswers.Add(1)
	} else {
		p.busyAnswers.Add(1)
	}
	return q
}

type panickingQuiescer struct{}

func (panickingQuiescer) Quiescent() bool { panic("quiescence probe panic") }

var (
	_ quiesce.Quiescer = (*staticQuiescer)(nil)
	_ quiesce.Quiescer = (*alternatingQuiescer)(nil)
	_ quiesce.Quiescer = (*switchableQuiescer)(nil)
	_ quiesce.Quiescer = panickingQuiescer{}
)

func quiescerModule(name string, p quiesce.Quiescer) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: (*quiesce.Quiescer)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return p, nil },
	}
}

func registerModules(reg *core.Registry, mods ...core.Module) []string {
	names := make([]string, 0, len(mods))
	for _, m := range mods {
		reg.Register(m)
		names = append(names, m.Name)
	}
	return names
}

func driveAtStart(reg *core.Registry, participants []string, action func(context.Context, *core.Registry) error) error {
	return reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageStart,
		Participants: participants,
		Action:       action,
	})
}

// TestSettleWithNoProviderReturnsNil checks that a registry without a quiescence provider settles.
func TestSettleWithNoProviderReturnsNil(t *testing.T) {
	reg := core.New()
	var settleErr error
	err := driveAtStart(reg, nil, func(ctx context.Context, reg *core.Registry) error {
		timeoutCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Second))
		defer cancel()
		settleErr = Settle(timeoutCtx, reg)
		return nil
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	if settleErr != nil {
		t.Fatalf("Settle with no provider returned %v, want nil", settleErr)
	}
}

// TestSettleReturnsNilWhenAllProvidersAreQuiescent checks that two consecutive quiescent rounds settle.
func TestSettleReturnsNilWhenAllProvidersAreQuiescent(t *testing.T) {
	reg := core.New()
	names := registerModules(reg,
		quiescerModule("alpha", newStaticQuiescer(true)),
		quiescerModule("beta", newStaticQuiescer(true)),
	)
	var settleErr error
	err := driveAtStart(reg, names, func(ctx context.Context, reg *core.Registry) error {
		timeoutCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Second))
		defer cancel()
		settleErr = Settle(timeoutCtx, reg)
		return nil
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	if settleErr != nil {
		t.Fatalf("Settle returned %v, want nil when every provider reports quiescent", settleErr)
	}
}

// TestSettleWaitsUntilAProviderBecomesQuiescent checks that Settle returns nil only after a
// provider that starts busy reports quiescent in two consecutive rounds.
func TestSettleWaitsUntilAProviderBecomesQuiescent(t *testing.T) {
	reg := core.New()
	p := newSwitchableQuiescer()
	names := registerModules(reg, quiescerModule("service", p))

	var mu sync.Mutex
	var order []string
	done := make(chan struct{})
	go func() {
		<-p.firstCall
		mu.Lock()
		order = append(order, "switch")
		mu.Unlock()
		p.quiescent.Store(true)
		close(done)
	}()

	var settleErr error
	err := driveAtStart(reg, names, func(ctx context.Context, reg *core.Registry) error {
		timeoutCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Second))
		defer cancel()
		settleErr = Settle(timeoutCtx, reg)
		mu.Lock()
		order = append(order, "settled")
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	if settleErr != nil {
		t.Fatalf("Settle returned %v, want nil after the provider became quiescent", settleErr)
	}
	select {
	case <-done:
	case <-time.After(coretest.Scale(time.Second)):
		t.Fatal("the switch was never recorded")
	}
	mu.Lock()
	gotOrder := slices.Clone(order)
	mu.Unlock()
	if want := []string{"switch", "settled"}; !slices.Equal(gotOrder, want) {
		t.Errorf("events happened in order %v, want %v: Settle returned before the switch was recorded",
			gotOrder, want)
	}
	if got := p.busyAnswers.Load(); got < 1 {
		t.Errorf("Quiescent answered busy %d times, want at least 1: the first ask precedes the switch", got)
	}
	if got := p.quiescentAnswers.Load(); got != 2 {
		t.Errorf("Quiescent answered quiescent %d times, want 2: Settle returns after two consecutive quiescent rounds",
			got)
	}
}

// TestSettleTimesOutNamingOnlyTheUnquiescentProvider checks that a provider alternating
// quiescent and busy times out and is named without a quiescent provider.
func TestSettleTimesOutNamingOnlyTheUnquiescentProvider(t *testing.T) {
	reg := core.New()
	alternating := &alternatingQuiescer{}
	names := registerModules(reg,
		quiescerModule("alpha", newStaticQuiescer(true)),
		quiescerModule("beta", alternating),
	)
	var settleErr error
	err := driveAtStart(reg, names, func(ctx context.Context, reg *core.Registry) error {
		timeoutCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Millisecond))
		defer cancel()
		settleErr = Settle(timeoutCtx, reg)
		return nil
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	if !errors.Is(settleErr, context.DeadlineExceeded) {
		t.Fatalf("Settle returned %v, want an error matching context.DeadlineExceeded", settleErr)
	}
	text := settleErr.Error()
	if !strings.Contains(text, "beta") {
		t.Errorf("error %q does not name beta, the provider that never settles", text)
	}
	if strings.Contains(text, "alpha") {
		t.Errorf("error %q names alpha, which always reports quiescent", text)
	}
}

// TestSettleNamesOnlyEnabledProviders checks that an unparticipating declarer does not
// shift the module-name pairing.
func TestSettleNamesOnlyEnabledProviders(t *testing.T) {
	reg := core.New()
	names := registerModules(reg,
		quiescerModule("alpha", newStaticQuiescer(false)),
		quiescerModule("beta", newStaticQuiescer(true)),
	)
	var settleErr error
	err := driveAtStart(reg, names[:1], func(ctx context.Context, reg *core.Registry) error {
		timeoutCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Millisecond))
		defer cancel()
		settleErr = Settle(timeoutCtx, reg)
		return nil
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	if !errors.Is(settleErr, context.DeadlineExceeded) {
		t.Fatalf("Settle returned %v, want an error matching context.DeadlineExceeded", settleErr)
	}
	text := settleErr.Error()
	if !strings.Contains(text, "alpha") {
		t.Errorf("error %q does not name alpha, the busy enabled provider", text)
	}
	if strings.Contains(text, "beta") {
		t.Errorf("error %q names beta, which is outside the participating set", text)
	}
	if strings.Contains(text, "*quiescetest.staticQuiescer") {
		t.Errorf("error %q fell back to a dynamic type instead of pairing module names", text)
	}
}

// TestProviderNamesFallsBackToDynamicTypes checks that mismatched provider counts are named by type.
func TestProviderNamesFallsBackToDynamicTypes(t *testing.T) {
	reg := core.New()
	reg.Register(quiescerModule("beta", newStaticQuiescer(true)))
	reg.Register(quiescerModule("alpha", newStaticQuiescer(true)))

	one := &alternatingQuiescer{}
	got := providerNames(reg, []quiesce.Quiescer{one})
	want := []string{fmt.Sprintf("%T", one)}
	if !slices.Equal(got, want) {
		t.Fatalf("providerNames with one provider = %v, want %v", got, want)
	}

	second := newStaticQuiescer(true)
	got = providerNames(reg, []quiesce.Quiescer{one, second})
	want = []string{"alpha", "beta"}
	if !slices.Equal(got, want) {
		t.Fatalf("providerNames with matching count = %v, want %v", got, want)
	}
}

// TestSettleDoesNotRecoverPanics checks that a panic in Quiescent reaches the caller.
func TestSettleDoesNotRecoverPanics(t *testing.T) {
	reg := core.New()
	names := registerModules(reg, quiescerModule("boom", panickingQuiescer{}))
	var recovered any
	err := driveAtStart(reg, names, func(ctx context.Context, reg *core.Registry) error {
		defer func() { recovered = recover() }()
		timeoutCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Second))
		defer cancel()
		_ = Settle(timeoutCtx, reg)
		return nil
	})
	if err != nil {
		t.Fatalf("Drive failed: %v", err)
	}
	if recovered != "quiescence probe panic" {
		t.Fatalf("Settle recovered panic %v or returned normally, want the panic to reach the caller", recovered)
	}
}
