package clock

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
)

// TestModuleDescriptor checks the descriptor fields and the clock New returns.
func TestModuleDescriptor(t *testing.T) {
	module := Module()
	if module.Name != ModuleName {
		t.Fatalf("Name = %q, want %q", module.Name, ModuleName)
	}
	if len(module.Requires) != 0 {
		t.Fatalf("Requires has %d entries, want none", len(module.Requires))
	}
	if len(module.Resources) != 0 {
		t.Fatalf("Resources has %d entries, want none", len(module.Resources))
	}
	if module.Prepare != nil {
		t.Fatal("Prepare is set, want none")
	}
	if len(module.Provides) != 1 {
		t.Fatalf("Provides has %d entries, want 1", len(module.Provides))
	}
	if module.Provides[0].Token != (*Clock)(nil) {
		t.Fatalf("Provides[0].Token = %v, want (*Clock)(nil)", module.Provides[0].Token)
	}
	if !module.Provides[0].Exclusive {
		t.Fatal("Provides[0] is not exclusive")
	}
	if module.New == nil {
		t.Fatal("New is nil")
	}
	product, err := module.New(context.Background(), core.New())
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	got, ok := product.(Clock)
	if !ok || got != Real() {
		t.Fatalf("New returned %v, want Real()", product)
	}
}

// TestModuleIsRegisteredInProcessRegistry checks that init registered the module in the process registry.
func TestModuleIsRegisteredInProcessRegistry(t *testing.T) {
	got, ok := core.ProcessRegistry.Lookup(ModuleName)
	if !ok {
		t.Fatalf("ProcessRegistry does not hold %q", ModuleName)
	}
	if got.Name != ModuleName {
		t.Fatalf("registered module name = %q, want %q", got.Name, ModuleName)
	}
}

// TestOfReturnsRealWithoutAProvider checks the fallback for an empty registry.
func TestOfReturnsRealWithoutAProvider(t *testing.T) {
	if got := Of(core.New()); got != Real() {
		t.Fatalf("Of(empty registry) = %T, want Real()", got)
	}
}

// TestOfReturnsRealAfterTheClockModuleIsConstructed checks the constructed clock module yields Real.
func TestOfReturnsRealAfterTheClockModuleIsConstructed(t *testing.T) {
	reg := core.New()
	reg.Register(Module())
	var got Clock
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{ModuleName},
		Action: func(_ context.Context, r *core.Registry) error {
			got = Of(r)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Drive returned error: %v", err)
	}
	if got != Real() {
		t.Fatalf("Of(reg) = %T, want Real()", got)
	}
}

// TestOfReturnsTheSuppliedClock checks that a supplied instance replaces the clock module's product.
func TestOfReturnsTheSuppliedClock(t *testing.T) {
	stub := &stubClock{now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}
	reg := core.New()
	reg.Register(Module())
	reg.Supply(stub, ModuleName)
	var got Clock
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{ModuleName},
		Action: func(_ context.Context, r *core.Registry) error {
			got = Of(r)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Drive returned error: %v", err)
	}
	if got != stub {
		t.Fatalf("Of(reg) = %T, want the supplied clock", got)
	}
}

// TestClockModuleExclusiveConflictFailsDrive checks the exclusive conflict fails the drive.
func TestClockModuleExclusiveConflictFailsDrive(t *testing.T) {
	reg := core.New()
	reg.Register(Module())
	reg.Register(clockProviderModule("other-clock", true))
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{ModuleName, "other-clock"},
	})
	if !errors.Is(err, core.ErrExclusiveViolated) {
		t.Fatalf("Drive error = %v, want core.ErrExclusiveViolated", err)
	}
}

// TestOfPanicsOnAmbiguousProviders checks that two foreign providers make Of panic with the ambiguity error.
func TestOfPanicsOnAmbiguousProviders(t *testing.T) {
	reg := core.New()
	reg.Register(clockProviderModule("clock-a", false))
	reg.Register(clockProviderModule("clock-b", false))
	var recovered any
	err := reg.Drive(context.Background(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{"clock-a", "clock-b"},
		Action: func(_ context.Context, r *core.Registry) error {
			recovered = recoverFrom(func() { _ = Of(r) })
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Drive returned error: %v", err)
	}
	if recovered == nil {
		t.Fatal("Of did not panic on ambiguous providers")
	}
	text := fmt.Sprint(recovered)
	if !strings.Contains(text, core.ErrAmbiguousProvider.Error()) {
		t.Fatalf("panic message %q does not carry %q", text, core.ErrAmbiguousProvider.Error())
	}
}

func clockProviderModule(name string, exclusive bool) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: (*Clock)(nil), Exclusive: exclusive}},
		New: func(context.Context, *core.Registry) (any, error) {
			return Real(), nil
		},
	}
}

func recoverFrom(f func()) (recovered any) {
	defer func() { recovered = recover() }()
	f()
	return nil
}
