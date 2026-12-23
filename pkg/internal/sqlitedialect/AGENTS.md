# pkg/internal/sqlitedialect

The SQLite dialect for GORM, kept in this repository so the database module
drives SQLite through `modernc.org/sqlite` directly.

## Origin and license

The package is copied from `glebarez/sqlite` v1.11.0, a fork of
`gorm.io/driver/sqlite`, under the MIT license; the upstream `License` is kept
verbatim as `LICENSE`. Its changes from upstream are the package rename to
`sqlitedialect`, `Translate` matching `modernc.org/sqlite`'s `*sqlite.Error`,
`Initialize` opening the DSN through `withDefaults`, and a connection wrapper
that turns the nil `driver.Result` modernc returns for a text executing no
statement into a non-nil zero result (prepared statements included). gofumpt
reflowed `var lmt = -1` to `lmt := -1` in `sqlite.go` and folded the `var (...)`
block in `errors.go`; import blocks are reorganized. The remaining function
bodies keep upstream's text.

Linters triggered by unchanged upstream bodies are waived file-wide only where
several functions trigger them: `errcheck` in `sqlite.go` and `migrator.go`.
Every single-site waiver is a line-level `//nolint` naming the linter and the
reason: `unused` in `ddlmod.go`; `errorlint` and `staticcheck` (ST1016 and the
SA1019 fallbacks in the connection wrapper) in `sqlite.go`; `govet` (shadow),
`rowserrcheck` and `staticcheck` (ST1003 and QF1008) in `migrator.go`.

## Boundaries

- **It is an internal package under the `pkg` module.** It registers no module
  and delivers no capability, and it is imported only from inside `pkg`.
- **The exported API is upstream's.** `DriverName`, `Dialector`, `Open`,
  `Migrator`, `Index` and `ErrConstraintsNotImplemented` keep their upstream
  names and behaviour; the DSN parameter set is `modernc.org/sqlite`'s own.
- **The defaults and empty-result wrapper apply to a DSN opened through
  `Initialize`.** A `Dialector` given an existing `Conn` opens no DSN. A raw
  `sql.Open(sqlitedialect.DriverName, dsn)` gets neither the defaults nor the
  wrapper; call sites add `_pragma=busy_timeout(5000)` and `_timezone=UTC`
  where they rely on the wait and on UTC times.
- **The defaults are a contract.** `withDefaults` adds `_time_format=sqlite`,
  `_pragma=busy_timeout(5000)` and `_timezone=UTC`, each only where the
  locator gives no value of its own (an empty first value counts as none),
  and leaves an empty locator and one starting with `?` alone. `pkg/db/sqlite`
  documents them as the engine's commitment, so a change of driver keeps
  them.
- **An empty effective busy-timeout alias adds the default.** `_timeout` wins
  over `_busy_timeout` by presence, as modernc's `dsnPick` does, so an empty
  `_timeout` or `_timeout=` beside `_busy_timeout=7000` leaves the default
  `_pragma=busy_timeout(5000)` in place.

## Running it

From the repository root, inside the `pkg` module:

```
go -C pkg test ./internal/sqlitedialect/...
env -C pkg golangci-lint run ./internal/sqlitedialect/...
env -C pkg golangci-lint fmt --diff ./internal/sqlitedialect/...
```
