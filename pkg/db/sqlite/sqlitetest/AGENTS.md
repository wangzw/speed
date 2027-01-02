# pkg/db/sqlite/sqlitetest

The SQLite database a host's tests open: `Open` puts a database file under
`t.TempDir`, drives `db.sqlite` and the modules it is given to the migration
stage in an assembly of its own, and returns the handle `db.sqlite`'s own `New`
built, with the given modules' migrations applied and their plugins installed.
The handle stays open until the test's cleanup, which ends the assembly and
closes the pool.

`OpenWith` opens it the same way with `Options`: `Query` adds parameters to the
fixture's locator, `DeclarationsOnly` takes the given modules in for their
declarations alone, `Log` routes the assembly's log records to a test, and
`SlowStatementThreshold` sets db.sqlite's slow-statement bound.
`Open` is `OpenWith` with the zero `Options`.

It registers no module and delivers nothing to an assembly of the host's. It is
the one database fixture exported outside `pkg`, so its signature and behaviour
are public: a change to either is breaking.

## Boundaries

- **It takes no configuration items.** The primary source holds
  `db.sqlite.dsn`, plus `db.sqlite.slow-statement-threshold` only when
  `Options.SlowStatementThreshold` is not zero (zero leaves db.sqlite's default,
  so it cannot switch the records off; a negative value fails the test), read by
  the real loader through `pkg/internal/configtest`. A given module's optional items take their
  defaults; a required item without a value fails the test through the loader's
  error, except under `Options.DeclarationsOnly`, where the given modules' items
  are not loaded at all. A test that needs connection pool settings builds its
  own assembly; a per-connection setting such as foreign keys or the busy
  timeout goes in `Options.Query`.
- **`Options.Query` is added to the fixture's own `file:` locator**, encoded by
  `url.Values.Encode`; the database file stays the fixture's. The driver and
  SQLite read the parameters as they read any locator's, so
  `_pragma=foreign_keys(1)` holds on every connection of the pool and a
  parameter the engine refuses, such as `cache=shared`, fails the test. `vfs`,
  `modeof` and `mode` name a VFS or a file or decide whether the database is a
  file at all, so `OpenWith` panics on them, naming the parameter, before it
  assembles anything: `mode=memory` and `vfs=memdb` would move the database off
  the file without an error.
- **The given modules are participants of the drive** unless
  `Options.DeclarationsOnly` is set, so their migrations are applied and their
  plugins are in force, and their own stage callbacks run up to `Migrate`. A
  module that requires a capability beyond `db.Database` and the configuration
  reader is given together with its provider. Passing the `config` module, the
  SQLite module or a module name twice is a caller's mistake: `Open` and
  `OpenWith` panic before they assemble anything, naming the module.
- **With `Options.DeclarationsOnly` the given modules are declarations only.**
  `db.sqlite` is the one participant and each given module is listed in the
  drive's `DeclaringOnly` with `AllResources`, so its migrations are applied in
  dependency order, its `BeforeMigrate` steps run and its plugins are
  installed, while none of its callbacks runs, its requirements are not
  checked, no capability it provides can be resolved and its input items are
  not loaded.
- **Each call is an assembly of its own** on a database file of its own, so two
  calls are two pools on two files. The locator survives `#`, `%`, `?` and a
  space in the temporary directory's path.
- **It imports no PostgreSQL package and not `pkg/internal/dbtest`.** A host's
  test closure gains the SQLite driver and nothing else; `deps_test.go` checks
  both that and that no non-test code under `pkg` imports this package.
- **There is no assembly-level log module by default**, so the engine's
  statement records go through the process default logger, as they do for
  `dbtest`. When `Options.Log` is not nil the fixture registers a `log.Logger`
  provider that writes every record, as text and without redaction rules, to
  that `testing.TB`, and makes it a participant. A given module that provides
  `log.Logger` as well leaves the capability with two providers, which fails
  the test through the assembly's ambiguous-provider error.
- **There is no PostgreSQL variant.** One, if it comes, is a subpackage of
  `pkg/db/postgres` of its own.

## Running it

```
env GOFLAGS=-count=1 go -C pkg test ./db/sqlite/sqlitetest/
```

It needs nothing but the Go toolchain. Every case keeps its database in its own
temporary directory and starts no listener.
