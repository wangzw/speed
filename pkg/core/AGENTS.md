# pkg/core

The module mechanism: the descriptor a module registers, the registry that
holds registrations and instances, the queries modules reach each other
through, and the lifecycle driver.

The API is the package's godoc. Read `core.Module`'s field comments before
adding a callback or a declaration seat.

## Boundaries

- **No third-party dependency, ever.** Every module imports this one, so a
  dependency added here lands in every host's dependency list. The
  standard library is the whole budget. The command tree, and everything
  needed to parse a command line, live in `pkg/config`: this package
  receives the modules of a run as literal lists of names and knows nothing
  about commands.
- **No knowledge of any capability, and no interpretation of any
  resource.** Both travel through the registry as opaque values; the
  module that defines a type is the one that reads it back. A `switch` on
  a concrete capability or resource type in this package is the shape to
  reject.
- **The descriptor's named fields are limited to what the registry itself
  interprets.** Outward metadata a mechanism elsewhere consumes is a
  resource, not a new field.
- **Registrations and the driver are single-goroutine.** Descriptors are
  written before the first drive and read-only after it; stages are
  strictly ordered and callbacks within a stage run one at a time. How far
  a drive advances is a parameter of that drive; the order of the stages it
  does advance through is not.
- **A callback panic is a failure of the drive, not a way out of it.** Each
  call of a stage callback, `Stop`, `Close`, the drive's action and the phase
  observer recovers its own panic on the driving goroutine and turns it into
  a `*CallbackPanic` that matches `ErrCallbackPanicked`; from there it takes
  the path a returned error takes: rollback, aggregation, a returned error,
  never a re-panic. Keep the recovery per call. A drive-level
  `defer`/`recover` loses which module and callback panicked, and runs
  shutdown on `runtime.Goexit`, which the contract leaves unsupported. A
  panic in a goroutine a module started is out of reach, and a host that
  calls a module's `Stop` or `Close` itself is outside the contract.
- **Every module callback the driver makes goes through `callObserved`.** It
  sends the phase observer's begin and end events, times the callback alone
  and recovers both the callback's and the observer's panic; a call site that
  calls a module callback another way hides it from the host. The action and
  the registry's own steps are not module callbacks and stay unobserved. The
  observer is the host's to write down or not: core writes no log and
  publishes no event for it.
- **A module decides whether it runs; core decides nothing about why.** A
  module that states `StateDisabled` with a reason is out of the enabled
  set for that run. Core propagates that fact and the reason as given — to
  the diagnostics, the `Enablement` query, and any dependent's failure —
  and never interprets it: it does not tell an optional configuration's
  absence from a mistake, and no decision may read the reason text. Whether
  a missing item is optional is the module's own judgement, expressed by
  returning `StateDisabled` or an error from `Prepare`.
- **An instance the host supplies is a module's instance, not a second way
  into the registry.** `Supply` assigns it to one registered module and it
  goes into the same instance table as a constructed one, so lookups,
  dependency planning and ordering have no rule of their own for it. The
  driver's own handling is limited to three things: the module joins the
  participating set when the drive begins, `Prepare` and `New` do not run for
  it, and shutdown releases it from the start of the drive, including when the
  drive never reached its construction. A failure text may say that a module's
  instance was supplied where that changes what the reader can do about it; that
  is wording, and decides nothing. A rule for supplied instances anywhere else
  is the shape to reject.

## Shape of a module

A capability is an interface; a token is a typed nil pointer to it; a
provider declares it in `Provides` and a consumer in `Requires`. The
requirement is also what orders construction and shutdown, with one
exception at shutdown: a module that declares `Serve` is an entry point, and
every entry point is stopped before any other module.

```go
package greeting

import (
	"context"

	"github.com/vislake/speed/pkg/core"
)

// Greeter is a capability: a set of methods, named by an interface.
type Greeter interface {
	Greet(name string) string
}

type plain struct{}

func (plain) Greet(name string) string { return "hello, " + name }

// Provider delivers the capability.
func Provider() core.Module {
	return core.Module{
		Name:     "greeting",
		Provides: []core.Provision{{Token: (*Greeter)(nil)}},
		New: func(context.Context, *core.Registry) (any, error) {
			return plain{}, nil
		},
	}
}

// Consumer takes the capability up without naming an implementation of it.
func Consumer() core.Module {
	return core.Module{
		Name:     "app",
		Requires: []core.Requirement{{Token: (*Greeter)(nil)}},
		New: func(_ context.Context, reg *core.Registry) (any, error) {
			greeter, err := core.Resolve[Greeter](reg)
			if err != nil {
				return nil, err
			}
			return greeter.Greet("world"), nil
		},
	}
}
```

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make lint
make check
```

CI runs the segments of `make check` as parallel jobs.
Tests here are the same-package unit suite
and need nothing installed beyond the Go toolchain.
