// Package quiescetest waits for the quiescence reports of a registry's
// modules. The design is docs/design/modules/design-quiesce.md.
package quiescetest

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/quiesce"
)

const (
	roundPause      = time.Millisecond
	quiescentRounds = 2
)

// Settle waits until every quiescence provider on reg reports quiescent in two
// consecutive rounds. Between rounds it yields the processor and pauses for a
// fixed real interval of at least one millisecond, unscaled.
// When ctx ends first, Settle returns an error wrapping ctx.Err() that names the
// providers last reported not quiescent, by module name or, when the enabled
// declarers and the resolved instances cannot be paired, by dynamic type.
// Settle advances no clock and starts no goroutine.
func Settle(ctx context.Context, reg *core.Registry) error {
	streak := 0
	var lastUnquiescent []string
	for {
		providers := core.ResolveAll[quiesce.Quiescer](reg)
		names := providerNames(reg, providers)
		var unquiescent []string
		for i, p := range providers {
			if !p.Quiescent() {
				unquiescent = append(unquiescent, names[i])
			}
		}
		if len(unquiescent) == 0 {
			streak++
			if streak >= quiescentRounds {
				return nil
			}
		} else {
			streak = 0
			lastUnquiescent = unquiescent
		}
		if err := pauseBetweenRounds(ctx); err != nil {
			return unsettledError(err, lastUnquiescent)
		}
	}
}

func pauseBetweenRounds(ctx context.Context) error {
	runtime.Gosched()
	timer := time.NewTimer(roundPause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func unsettledError(ctxErr error, names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("quiesce: quiescence was not confirmed in %d consecutive rounds "+
			"before the context ended: %w", quiescentRounds, ctxErr)
	}
	return fmt.Errorf("quiesce: providers last reported not quiescent: %s: %w",
		strings.Join(names, ", "), ctxErr)
}

func providerNames(reg *core.Registry, providers []quiesce.Quiescer) []string {
	names := enabledDeclarers(reg)
	if len(names) == len(providers) {
		return names
	}
	out := make([]string, len(providers))
	for i, p := range providers {
		out[i] = fmt.Sprintf("%T", p)
	}
	return out
}

func enabledDeclarers(reg *core.Registry) []string {
	var names []string
	for _, m := range reg.Modules() {
		if !providesQuiescer(m) {
			continue
		}
		if e, ok := reg.Enablement(m.Name); ok && e.State == core.StateDisabled {
			continue
		}
		names = append(names, m.Name)
	}
	slices.Sort(names)
	return names
}

func providesQuiescer(m core.Module) bool {
	for _, prov := range m.Provides {
		if prov.Token == (*quiesce.Quiescer)(nil) {
			return true
		}
	}
	return false
}
