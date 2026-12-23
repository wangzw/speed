# pkg/clock

The time source: reading the current instant, arming one-shot timers,
tickers and deferred functions, and deadlines that end by this clock rather
than by the machine's. The root package is the capability and its module;
`clocktest` is the manual clock a test supplies in its place.

- `pkg/clock` — `Clock`, `Timer`, `Ticker`, `Real`, `NowUTC`,
  `WithDeadline`, `WithTimeout`, `WithDeadlineCause`, `WithTimeoutCause`,
  `Of`, and the module `clock`, which
  delivers `Real()` exclusively.
- `pkg/clock/clocktest` — `Manual`, a clock that moves only when the test
  calls `Advance` or `Set`, and reports how many timers wait and when each
  is due, earliest first.

The API is the package's godoc; the design is
`docs/design/modules/design-clock.md`.

## Boundaries

- **A module takes the clock through `Of`, never through a package-level
  value.** It declares `core.Requirement{Token: (*clock.Clock)(nil),
  Optional: true}` and calls `Of(reg)` in `New` or a later stage; with no
  provider it gets `Real()`. A host replaces the clock by supplying an
  instance for `ModuleName`. Nothing here is a settable global, so two
  registries in one process keep their own clocks.
- **Only what goes through a `Clock` follows it.** Timers inside third-party
  libraries (`net/http` server timeouts, the telemetry SDK's periodic
  reader, GORM and driver timeouts, backend client reconnects) and the
  clocks of backend services (SQL `now()`, key-value and message TTLs) run
  on real time whatever the supplied clock does. A test that advances a
  manual clock does not make a key expire early.
- **`clocktest` is for tests.** Non-test code anywhere in `pkg` does not
  import it; `deps_test.go` holds that, together with the rule that the root
  package imports the standard library and `pkg/core` only and `clocktest`
  the standard library and `pkg/clock` only.
- **`Manual` never blocks the caller of `Advance` or `Set`.** Firing puts a
  value into a channel of capacity one without waiting and starts each
  `AfterFunc` function on a goroutine of its own. A change that makes
  advancing wait for a reader or a function is the shape to reject: a test
  that advances from inside such a function would deadlock.
- **A clock deadline does not slip when the clock moves during the call.**
  On a clock other than `Real()`, `WithDeadline` reads `Now` again after
  arming its timer, ends the context at once when the reading has reached
  the deadline, and re-arms while the reading moved, until two readings
  agree, at most eight times; after the last re-arm the timer stands, so a
  clock that reads monotonic machine time other than `Real()` can end a
  derived context late by at most the movement between the last two reads. A
  change that arms from a single reading is the shape to reject: an `Advance`
  between the read and the arming makes the context end late. To wait for an
  absolute instant, wait on `Done` of the context `WithDeadline(ctx, c, t)`
  returns; reading `Now` and arming the difference has the same race.

## Running the checks

From the repository root:

```
GOFLAGS=-count=1 go -C pkg test -race ./clock/...
env -C pkg golangci-lint run ./clock/...
```
