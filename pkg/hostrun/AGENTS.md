# pkg/hostrun

The signal runner a host's `main` uses: `SignalContext(parent, sigs...)` returns
a context that the first watched signal cancels, and a `stop` function. It is
a package of its own, not a module: it registers nothing, declares no
configuration or resource, and takes part in no lifecycle stage. The package's
godoc is the API; the design is in `docs/design/modules/design-hostrun.md`.

## Boundaries

- **The standard library is the whole dependency budget.** The package's own
  code imports no other `pkg` package, and no module imports it; only a host's
  `main` does. A dependency on `pkg/core`, `pkg/config` or any module is the
  shape to reject. Its tests may use `pkg/core/coretest` for wait bounds.
- **The first signal cancels, and the second is not ours.** On the first signal
  the registration is released before the context is cancelled, so a signal that
  arrives after the cancellation is observed gets the operating system's default
  handling unless something else in the process still watches it. Cancelling
  first and releasing after is the shape to reject.
- **The registration is in force before `SignalContext` returns.** A signal that
  arrives during startup cancels the context; the cancellation stays visible to a
  reader that looks later.
- **No forced stop.** No stop deadline, no `os.Exit`, no host callback on the
  second signal. A host that needs its own path on the second signal does not use
  this package.
- **Tests that touch process-wide signal state.** In-process tests use a signal
  nothing else in the package uses, run sequentially, and never call
  `t.Parallel`; a test that needs a default handling to take effect runs in a
  child process, because the default of `SIGTERM` ends the process.
