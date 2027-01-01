# pkg/loop

The shared primitive for per-replica background work: a loop a module holds,
starts in its own `Start` and stops in its own `Stop`. It calls the module's
run function at start, on an interval, on a coalesced wake and after a
backoff, one run at a time; recovers a panicking run; stops within the
caller's bound; and reports whether it is quiescent. Beside it, a `Bump` of
the change sequence wakes every goroutine waiting for a value above the one
it last saw. It registers no module and delivers no capability.

- `pkg/loop` — `Options`, `New`, and `Loop` with `Start`, `Wake`, `Stop` and
  `Quiescent`; `*Loop` implements `quiesce.Quiescer`. `Sequence` with
  `Bump`, `Current` and `Wait`.

The API is the package's godoc; the design is
`docs/design/modules/design-loop.md`, and the decision is
`docs/adr/adr-background-loop.md`.

## Boundaries

- **A loop belongs to its module, not to the registry.** The module
  constructs it, starts it in `Start` and stops it in `Stop` with a bounded
  context. Nothing here resolves from a registry or drives a lifecycle stage;
  a change that registers loops with a central driver or starts them outside
  their module is the shape to reject (`docs/adr/adr-jobs-scope.md`).
- **Effects stay per replica.** A loop does not converge work across
  replicas; work that must happen once for the whole platform is `pkg/jobs`'s.
- **Only `Stop` ends a loop.** The run context carries the values of the
  context `Start` received, the logger included, but not its cancellation:
  the host cancels the drive context before any module's `Stop`.
- **Time goes through `Options.Clock`.** Non-test code arms no timer through
  the `time` package and reads no `time.Now`; a module passes `clock.Of(reg)`
  so that a supplied manual clock drives the loop.
- **The lock is never held across `run` or a log write.** `Wake` and
  `Quiescent` never wait for a run.
- **A `Sequence` lives in one process's memory.** It is not persisted; a
  change other replicas must see goes through the event bus or change log.
- **Imports.** Non-test code imports the standard library, `pkg/clock`,
  `pkg/log` and `pkg/quiesce` only; `deps_test.go` holds that.

## Running the checks

From the repository root:

```
GOFLAGS=-count=1 go -C pkg test -race ./loop/...
env -C pkg golangci-lint run ./loop/...
```
