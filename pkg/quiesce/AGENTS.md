# pkg/quiesce

The quiescence contract between background work and tests: a module with
background work reports whether it is quiescent right now, and a test
collects those reports through the registry and waits until all of them
hold before it asserts.

- `pkg/quiesce` — `Quiescer`, a capability a module declares in `Provides`
  as `(*quiesce.Quiescer)(nil)`, not exclusive. It registers no module.
- `pkg/quiesce/quiescetest` — `Settle(ctx, reg)`, which asks every provider
  until two rounds in a row find all of them quiescent, or reports the ones
  that are not when `ctx` ends.

The API is the package's godoc; the design, including what quiescent means,
is `docs/design/modules/design-quiesce.md`.

## Boundaries

- **The root package imports the standard library only.** Every module with
  background work imports it, so anything reached from here lands in each of
  their closures. `deps_test.go` holds that, together with the rule that
  `quiescetest` imports the standard library, `pkg/core` and `pkg/quiesce`
  only, and that no non-test code in `pkg` imports `quiescetest`.
- **`Settle` does not move time.** It never advances a clock; a test that
  needs a timer to come due advances its `clocktest.Manual` and then calls
  `Settle`.
- **`Settle` never waits on a module.** It only calls `Quiescent`, which
  reads state and does not block on the work; its own pause between rounds
  is a fixed real-time pause of at least one millisecond, and the caller's `ctx`
  bounds the whole wait.

## Running the checks

From the repository root:

```
GOFLAGS=-count=1 go -C pkg test -race ./quiesce/...
env -C pkg golangci-lint run ./quiesce/...
```
