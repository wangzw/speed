# pkg/db/sqlite/sqlitetest

The SQLite database a host's tests open: `Open` puts a database file under
`t.TempDir`, drives `db.sqlite` and the modules it is given to the migration
stage in an assembly of its own, and returns the handle `db.sqlite`'s own `New`
built, with the given modules' migrations applied and their plugins installed.
The handle stays open until the test's cleanup, which ends the assembly and
closes the pool.

It registers no module and delivers nothing to an assembly of the host's. It is
the one database fixture exported outside `pkg`, so its signature and behaviour
are public: a change to either is breaking.

## Boundaries

- **It takes no configuration.** The primary source holds `db.sqlite.dsn` and
  nothing else, read by the real loader through `pkg/internal/configtest`. A
  given module's optional items take their defaults; a required item without a
  value fails the test through the loader's error. A test that needs connection
  pool or busy-timeout settings builds its own assembly.
- **The given modules are participants of the drive**, so their migrations are
  applied and their plugins are in force, and their own stage callbacks run up to
  `Migrate`. A module that requires a capability beyond `db.Database` and the
  configuration reader is given together with its provider. Passing the `config`
  module, the SQLite module or a module name twice is a caller's mistake:
  `Open` panics before it assembles anything, naming the module.
- **Each call is an assembly of its own** on a database file of its own, so two
  calls are two pools on two files. The locator survives `#`, `%`, `?` and a
  space in the temporary directory's path.
- **It imports no PostgreSQL package and not `pkg/internal/dbtest`.** A host's
  test closure gains the SQLite driver and nothing else; `deps_test.go` checks
  both that and that no non-test code under `pkg` imports this package.
- **There is no assembly-level log module in it**, so the engine's statement
  records go through the process default logger, as they do for `dbtest`.
- **There is no PostgreSQL variant.** One, if it comes, is a subpackage of
  `pkg/db/postgres` of its own.

## Running it

```
env GOFLAGS=-count=1 go -C pkg test ./db/sqlite/sqlitetest/
```

It needs nothing but the Go toolchain. Every case keeps its database in its own
temporary directory and starts no listener.
