# pkg/db

The database module: it delivers the capability the modules with data take up —
the connection, its pool, the plugin installations, the field encryption and the
migration run — and defines the resources a module declares its migrations and
plugins through.

The root package carries the contract and everything the engines share, and it
wraps GORM rather than abstracting it: the calling surface is `*gorm.DB`, and
nothing here sits on top of it but the after-commit work `Transact` adds to
GORM's transaction. Concrete engines are subpackages — `postgres`,
`sqlite` — and each registers one module, binds its own driver, and declares the
same capability exclusively.

The API is the package's godoc, the root package's and each subpackage's. Read
`Spec`'s field comments before adding an implementation.

## Boundaries

- **The root package imports no dialect driver.** Its third-party surface is
  GORM and GORM's own closure, plus what reading configuration through
  `pkg/config` brings with it, and no more, so a host that imports this package
  carries no engine but the one it deploys on. Nothing enforces that at compile
  time — an implementation subpackage and the root package are one module, so
  both drivers are in one dependency list — and `TestRootPackageImportsNoDriver`
  in `deps_test.go` is the gate that stands in for it.
- **A driver belongs to the subpackage that binds it.** The root package reaches
  an engine only through the `Spec.Dialector` an implementation hands it.
- **The one test fixture exported to hosts is `sqlite/sqlitetest`.** `Open`
  drives the SQLite module and the modules it is given to the migration stage in
  an assembly of its own and holds the handle until the test ends. `OpenWith`
  adds query parameters to the fixture's locator and a declarations-only mode;
  neither takes configuration items. It imports no PostgreSQL package and not
  `pkg/internal/dbtest`, which imports both drivers, and no non-test code of
  `pkg` imports it; `sqlitetest/deps_test.go` holds both.
- **The root package registers no module of its own.** Each engine's subpackage
  does it in its own `init`, so a host that imports an engine has it available
  as soon as a command names it on its tree. The command has to name it: the
  capability is delivered exclusively and the dependency closure does not pull
  an exclusive provider in on its own, so leaving every engine out of the tree
  is how an assembly runs without a database. The root package does import
  `pkg/log`, whose initialisation registers the module named `log`, so a binary
  that imports it carries that registered module, which takes part where a
  command tree names it and on entries that take every registered module.
- **The stance fails the startup; it does not stand the module down.** A named
  implementation whose locator is absent or blank returns an error naming the
  key, because a module taken in at run level has to start. `StateDisabled` is
  not something an implementation states — resolution gives it, and only to a
  provider that stands down over an exclusive claim.
- **A new engine is a subpackage, a `Dialect` value, a bind-variable limit,
  and a namespace of its own.** The dialect value is also the name of the
  subdirectory the engine's migrations are read from, so it has to stay a
  single path element. `Dialect.MaxBindVariables` answers the most values one
  statement can bind on that engine, as its driver and server enforce it, and
  0 for a value it does not know: a new engine adds its case there, and the
  engine's subpackage holds the number to what the engine accepts. The
  namespace must be one of its own: the configuration manifest is collected from
  every registered module, so two implementations declaring items on one path
  conflict as soon as a host imports both — a conflict the collection raises on
  its own, which resolution never gets a chance to clear.
- **A dialect carries migrations only if it meets all three admission
  conditions**, because the engine-neutral migration suite holds them on every
  engine it runs on: DDL goes inside a transaction, a migration file of several
  statements is run by the driver's own path for that without this module
  splitting SQL text, and an engine that appears in multi-replica deployments
  supplies a cross-process mutex. The first two are properties of the driver and
  are observed there; the third is `Spec.NewMigrationLock`.
- **The process lock on a database file is opt-in and belongs to the product,
  not to the pool.** An engine whose database is a file a second process could
  open gives `Spec.Exclusive`; `NewModule` then declares the `exclusive` item
  (default false, declared by no other engine) and, when it is true, calls the
  hook in `New` after the configuration and the logger are taken and before the
  handle is opened. The product keeps the release function it returns: the
  module's `Close` callback runs it after the pool is closed, and every failed
  path of `newDatabase` runs it, at most once whichever comes first. The
  free-standing `Close(handle)` knows no lock and releases none. A hook that
  returns a nil release has nothing to hold, and `New` goes on. SQLite's hook is
  `LockDatabase`: a non-blocking advisory lock on `<resolved database
  file>.lock` (`flock` on Unix, `LockFileEx` on Windows), registered by resolved
  path in the process so that a second holder in the same process shares the
  lock instead of failing against it. A locator that names no lockable file
  (temporary, memory, `memdb`, `mode=ro`, `immutable`, or one the locator reader
  refuses) takes no lock and is not an error; the open that follows reports a
  refused locator as it always has. `ErrDatabaseInUse` belongs to the SQLite
  subpackage and is not an entry of the root package's sentinel table; it wraps
  `%w`, names the database path and nothing about the holder. The lock file is
  left in place on release. The lock cases run the cross-process ones by
  re-executing the test binary, each in its own `t.TempDir()`.
- **Migrations are declared by the module that owns the tables.** This module
  applies them and writes none of its own: a table belongs to whoever declares
  it, and the record table is the one exception because reading it is how a run
  learns what is already applied.
- **A host reads the migration state through this package, never through the
  record table.** `AppliedMigrations` reads `db_migrations` and creates
  nothing, so it runs on a handle a host opened before assembly;
  `DeclaredMigrations` reads descriptors only, needs no drive, and answers for
  every registered module with the run's own collection, admission and order.
  Unknown-record detection judges by that same every-registered-module answer,
  never by the drive's declaring set: commands may apply different sets, and a
  record another command applied is legitimate. `BeforeMigrate` hooks take the
  migrations' own domain, run under the mutex before the first pending
  migration and only when one is pending, and sit outside the run's pinned
  connection.
- **The sentinel table is closed at five entries and there is no sixth.**
  Encryption and decryption failures are run-time errors that belong to the
  statement that hit them and get no sentinel here; a new class of startup
  failure is a decision, not an addition, and `ErrForeignInstance` is one that
  was decided. A constraint refusal is a run-time
  error too, and it is classified with GORM's own `gorm.ErrDuplicatedKey` and
  `gorm.ErrForeignKeyViolated`, attached beside the driver's error rather than
  in its place. A lock wait the engine gave up on is classified the same way
  with `ErrBusy`, a run-time class this package defines because GORM has none
  for it, kept out of the startup table; an engine reports it through the
  optional `Spec.Busy`, and an error whose context ended carries the context's
  error, not `ErrBusy`.
- **`Migrate` accepts only an instance this module's own `New` built.** A host
  may supply an instance for the module, and neither `Prepare` nor `New` then
  runs; the plugins and the encryption serializer are installed in `New`, so a
  handle that did not come through it has none of them, and nothing later would
  say so. `ownProduct` judges the origin — the product type and the module name
  it carries, not what its handle carries — before the configuration is read,
  the mutex is taken or a statement is issued, and refuses anything else with
  `ErrForeignInstance`: the host's own implementation of `Database`, a test's
  stand-in, another implementation's product. A host that wants to supply a
  database builds it with this module's own `New` in a registry of its own.
  `Close` is the other direction: it releases the pool behind whatever instance
  reports a handle with one through `Database`, a refused one included, because
  the rollback after the refusal reaches it and nothing else releases it once
  the drive has begun. An instance that gives it no pool to release — a typed
  nil pointer, one whose `DB` panics, one whose handle has no pool to reach or
  panics when asked for it — is left alone: a pool the host's own code holds
  behind it is the host's, and a panic or an error out of the cleanup would
  replace or bury the error the rollback is carrying. A test that needs a
  stand-in for the capability supplies it to a placeholder module that declares
  only `db.Database`, since a drive that reaches `Migrate` refuses it for an
  engine.
- **The module's `Close` waits, within `close-wait`, for the connections in
  use to come back.** `database/sql` closes only idle connections when the
  pool closes and each busy one when it is returned, so `CloseWithin` closes
  the pool and then waits for the pool's open-connection count to reach zero,
  and returns `*ConnectionsHeldError` (its `Unwrap` is
  `context.DeadlineExceeded`) with the count left when the bound passes. The
  module's `Close` uses the bound the product's own `New` read, defaulting to
  5 seconds; an instance this module did not build is closed without
  waiting, and `Close` itself never waits. `ConnectionsHeldError` is an error
  type returned at shutdown, not a sentinel, and the sentinel table stays at
  five entries.
- **A declaration's `InForce` is asked once, in `New`, after the enablement
  check.** A declaration from a module that does not run is dropped before its
  condition is asked; an `AllResources` override passes the enablement check,
  not the condition. An error from the condition fails the startup under
  `ErrPluginFailed`, naming the declaring module, before the connection is
  opened; false drops the declaration. `Open` reuses the list `New` collected
  and asks nothing again, so the delivered handle and every connection built
  from it carry the same plugins. What the condition reads is the declaring
  module's business: one that misreads its own configuration leaves its plugin
  off, and nothing here can tell.
- **The mark `Open` installs lives in the connection's plugin table, ahead of
  the declared plugins.** It names the delivered handle, and `OpenedFrom` reads
  it. The plugin table is the one piece of a handle every derived session — a
  `WithContext`, a `Session`, a transaction — shares by reference; a context
  value is gone at the first `WithContext` and a statement setting at the first
  new statement, and `OpenedFrom` answering false there sends a plugin's row to
  a database no migration reached, with nothing reporting it. Installing it
  after the declared plugins leaves their `Initialize` unable to ask.
- **The engine marker every handle carries lives in its plugin table too,
  installed by `openHandle` before either caller installs the declared
  plugins.** It holds the engine's dialect, which is how a callback holding
  nothing but a statement reads the statement's identifiers by that engine's
  rules (`namesColumn`).
- **`Connection` bounds the wait for a connection, and nothing else.** It takes
  a connection of the pool the handle it is handed is on — this package's or a
  host's own, a `ConnPool` that is a `*sql.DB` or names one through
  `gorm.GetDBConnector` — and runs `fn` on it under the caller's context; a
  handle already on one connection (a transaction, a pinned session), or on a
  wrapper naming no pool, runs `fn` on itself (`pooledOn`). It reads, sets and
  restores no lock timeout: a statement in `fn`
  waits for a lock as its engine makes it wait: on SQLite for the connection's
  busy timeout, or until the statement's context ends the wait, and on
  PostgreSQL until the context, `lock_timeout` or `statement_timeout` ends it.
  A wrapper that reset a timeout
  before a statement would cost a round trip on every audited row and would
  put a statement ahead of `ROLLBACK TO SAVEPOINT` inside a transaction
  PostgreSQL has aborted.
- `PoolOf` reports the pool a session's statements run against — the handle's
  own pool, the pool a transaction was begun on, or the pool `Connection` took
  its pinned connection from — and `nil` otherwise. A pinned session itself
  hands GORM no pool, so `DB()` and `Connection` on it fail as before.
- **What `fn` leaves open on the connection never holds its release up.** The
  session is pinned to a wrapper of the connection (`pinnedConn`) that records
  each transaction begun on it and ties each result set to the call's end:
  when `fn` returns or panics, the transactions still open are rolled back on
  the connection and the result sets closed, then the connection goes back.
  Left to `database/sql`, a transaction under a context that never ends holds
  the connection's close for good, and one it rolls back when a context ends
  is rolled back on a goroutine of its own that asks for the connection to be
  dropped — on `:memory:`, the database with it — racing the release.
- **After-commit work rides on the context, and only `Transact` or a `Pending`
  runs it** (`aftercommit.go`). `AfterCommit` registers with the nearest scope
  the context carries: a transaction `Transact` began, or a `Pending` from
  `WithAfterCommit` that its holder runs after its own commit or discards. The
  party that opens the transaction goes through one of the two; in a
  transaction begun through GORM directly (`Transaction`, `Begin`) registration
  answers `ErrNoAfterCommit` instead of being dropped, and `ErrNoAfterCommit` is
  a run-time class beside `ErrBusy`, not a sixth sentinel. A savepoint opened
  through GORM directly inside `Transact` is not seen, a transaction on a
  `PrepareStmt` session, derived from `Transact`'s `tx` or begun through GORM
  directly, is foreign to after-commit work and registration there answers
  `ErrNoAfterCommit`, and a handle with
  `DisableNestedTransaction` is not supported. The functions return nothing: a
  registrant handles its own failure, and this package logs only a panic, at
  Error, with no error text of its own.
- **`Listen` opens a connection of its own, outside the pool, and only an
  engine that sets `Spec.Listen` can.** It takes the delivered instance's
  locator, so no caller holds a second copy of the credentials, and the
  connection neither counts against `max-open-conns` nor waits for the pool.
  The PostgreSQL subpackage implements it with the pgx driver it already binds;
  the root package still imports no driver. SQLite sets no `Spec.Listen`, and an
  instance this module's `New` did not build has no locator to give, so both
  answer with an error wrapping `errors.ErrUnsupported`, not a sentinel of this
  package: the sentinel table stays closed. A connection or `LISTEN` failure
  wraps `ErrConnectFailed` and never echoes the locator. The caller owns the
  connection: it closes it, and after `Wait` returns an error other than its
  context's it opens a new one and assumes the notifications in between are
  lost.
- **The SQLite subpackage refuses a locator in shared-cache mode**, delivered or
  opened: its `Dialector` fails to initialise (`sharesCache`). The driver waits
  for a shared-cache table lock through `sqlite3_unlock_notify`, which the busy
  timeout does not end and the statement's context does. The locator is read as the driver hands
  it to SQLite and as SQLite parses it (`readLocator`, `sqliteURI`) — the URI
  ending at a `#`, `%HH` decoded in the name and the parameters, an escaped NUL
  ending the part it is in, an empty parameter name skipped, the last of a
  repeated parameter taken, the VFS the URI or the driver names, the driver's
  as a C string ending at a NUL — and so is the one `connectionScoped` reads; a
  reading that differs from SQLite's opens a shape nothing bounds, or a private
  database under a pool. The cases in `scope_test.go` hold both readings to
  what two real connections observe.
- **A SQLite lock wait lasts the busy timeout on Linux, and the guarantee
  lives in the dependency pins.** For a statement whose context can end
  (`ctx.Done()` is non-nil), the pure-Go driver installs a busy handler that
  waits with Go timers and ends the wait when the timeout passes or the
  context is done. A statement without such a context, including `COMMIT` and
  `ROLLBACK` as this module sends them and a `BEGIN` through
  `driver.Conn.Begin`, keeps SQLite's default busy callback, which sleeps in
  `nanosleep(2)`; a signal ends that sleep early, and the Go runtime signals
  threads with SIGURG to preempt goroutines.
  `modernc.org/libc` resumes the sleep for the time left after such a signal
  from v1.75.6 on, and nothing in this module changes the handler: the
  versions `pkg/go.mod` pins are the whole mechanism, so a downgrade that
  predates either the Go busy handler or the libc sleep fix brings back a wait
  that gives up early under load. The in-repo dialect
  (`pkg/internal/sqlitedialect`) supplies the 5-second busy timeout,
  `_time_format=sqlite` and `_timezone=UTC` on a locator that names none of
  them, so every connection defaults to the same lock wait, the sqlite text
  time format and times written and read in UTC. The locator keys this engine
  commits to keep across a change of driver, with their defaults, are listed
  in the `sqlite` package's godoc, and `defaults_test.go` holds each one to
  every connection of a pool whatever order the locator writes them in.
  `sqlite/busywait_linux_test.go` holds the pin over a background-context
  statement by signalling the waiting thread every millisecond and requiring
  the wait to last the busy timeout. It compiles on Linux only, so it runs on
  the CI runners and not on a macOS checkout, and
  `tools/check_test_tiers.py` checks that a workflow platform compiles it.
- **The SQLite subpackage begins every transaction itself**
  (`transactionConn.BeginTx`, `beginStatement`): IMMEDIATE, unless the
  locator's `_txlock` names another mode; DEFERRED for one begun read-only, and
  on a `mode=ro` locator naming no mode. `BeginTx` sends BEGIN and its
  DEFERRED retry with the caller's context: one that ends during the lock wait
  ends the wait with the context's error, no transaction is open, and the
  connection serves later statements. `Begin` sends the background context,
  and `Commit` and `Rollback` also use it because `driver.Tx` carries no
  context. Under SQLite's DEFERRED default a transaction that
  read first is refused the write lock at once under any concurrent writer,
  and the driver's own begin stays DEFERRED unless the locator names a mode
  and does not fall back to DEFERRED when `query_only` refuses the begin.
  `transactions_test.go` holds the mode to the lock a second connection
  observes.
- **The SQLite subpackage lets the writers on one database file through its
  write gate one at a time, in the order they arrive** (`writegate.go`,
  `transactionConn.queueWrite`, `BeginTx`, `ExecContext`,
  `zeroResultStmt.ExecContext`). A transaction begun IMMEDIATE or EXCLUSIVE
  queues before its BEGIN and holds the gate until it ends; a statement sent
  through Exec outside a transaction, prepared or not, holds it while it runs.
  Queries, transactions begun read-only or DEFERRED, and statements inside a
  transaction do not queue. The order is the gate's own waiter list: neither
  `sync.Mutex` nor a channel wakes its waiters in arrival order. Every way a
  turn ends lets the next writer through — commit, rollback, the rollback after
  a refused commit, a failed BEGIN, SQLite ending the transaction itself and
  `transactionConn.Close`, on a panic too; a path that misses one leaves every
  writer on the file waiting out its busy timeout. The wait ends with the
  statement's context or the connection's busy timeout, read at each contended
  wait because a statement can change it. A statement that waited runs with
  the busy timeout lowered to what is left, so the queue and SQLite's lock wait
  share one busy timeout, and gets it back once it returns unless it set
  another one itself; a connection where that fails is reported invalid. A
  turn that never comes sends the statement with a busy timeout of zero so
  that SQLite refuses it itself: an error made here would leave the driver's
  error off the chain, and `dbsuite.BusyRefusals` requires the driver's own
  text. The pragmas go through the inner connection, never `ExecContext`,
  which would queue behind itself. Writes sent through the query path
  (`UPDATE … RETURNING` read through `Rows` or `Scan`) and a transaction begun
  by an Exec of `BEGIN` are outside the queue.
  `writerqueue_test.go` holds the order to the commit order a table records,
  a turn that never comes to `ErrBusy` and the release when SQLite ends a
  transaction; `writegate_test.go` holds the gate, the pragmas around a queued
  statement and the other release paths.
- **A transaction begun read-only refuses writes until it ends.** `BeginTx`
  with `ReadOnly` set turns the connection's `query_only` on after the BEGIN
  when it was off, and `Commit` and `Rollback` turn it back off, so a data
  write or schema change inside fails with SQLite's `SQLITE_READONLY` while
  reads go on; a connection whose `query_only` was already on keeps it on. A
  connection whose setting could not be restored is reported invalid, so the
  pool drops it. `query_only` is judged when a statement runs, which is why it
  is used rather than an authorizer, judged when a statement is compiled: a
  statement prepared before the transaction would pass an authorizer. The
  refusal is not classified. `readonly_test.go` holds the refusal, the reads
  that follow it and the connection's state after the transaction.
  GORM's nested `Transaction` with `ReadOnly` runs as a savepoint inside the
  outer transaction and does not make an outer write transaction read-only.
- **A transaction runs on every locator whose connections cannot write.**
  SQLite begins an IMMEDIATE transaction on a database it opened read-only
  (`mode=ro`, `immutable=1`, a file the process may not write) as a read
  transaction, but refuses it outright on a connection whose `query_only` is
  on; `BeginTx` begins DEFERRED there, whatever mode the locator names, and
  asks the connection only when SQLite refused the BEGIN, since a statement can
  turn `query_only` on for one connection of the pool. A connection that does
  not answer is taken for one whose `query_only` is off, so the refusal it gave
  stays the caller's error. Reading `query_only` out of the locator instead
  misses every spelling of the pragma and every connection a statement changed.
  `readonly_test.go` runs a transaction on each read-only shape, and
  `transactions_test.go` holds the fallback to every answer a connection can
  give.
- **A SQLite statement whose context ends while it runs is interrupted, and a
  transaction SQLite ended on its own runs nothing more.** The driver calls
  `sqlite3_interrupt` and the statement fails with the context's error,
  leaving none of its own changes. SQLite rolls an explicit transaction back
  by itself when a write inside it is interrupted, and on some other errors;
  `database/sql` does not know, and its next statement on that `Tx` would run
  in autocommit. The subpackage notices that SQLite ended the transaction and
  fails every later statement and the `Commit` of that transaction with an
  error wrapping the one the ending statement returned, while `Rollback`
  succeeds. A transaction whose own context ends is rolled back by
  `database/sql`, and the connection goes back to the pool. The cases in
  `cancel_test.go` hold each of these under `-race`, together with
  interruption racing the pool's close, a rollback and the release of a
  `Connection`.
- **The GORM logger every handle carries writes through the log module, and
  writes no value a statement binds or reads** (`statementLogger`). It writes
  through the `*slog.Logger` its
  module's `New` took up (`Spec.logger`): the log capability's `Named` logger,
  so that every record carries the module's own name, `module=db.sqlite` or
  `module=db.postgres`, or, when the assembly delivers none, the log package's
  process default logger with that attribute stamped on it. It is never read
  from a statement's context (`log.FromContext`): a context given attributes and
  no logger answers with a logger derived from the process default one, which
  the log package's public interface cannot tell from an injected logger, and an
  injected logger's `module` is its injector's. The guarantees of no bound or read value, no error
  text and no `Scan` text are those of a statement's record. The one input item
  of this logger is `slow-statement-threshold` (`SlowStatementThresholdKey`,
  default 200ms): a statement slower than it is a `slow statement` record, `0s`
  writes none, a negative value fails `Prepare`, and `Open`'s connections share
  the product's value; it changes no other record. The threshold is compared
  with elapsed time as configured and is never scaled by build mode: in a binary
  built with `-race`, SQLite statements can run an order of magnitude slower or
  more, and an assembly built that way raises the item in that environment's
  configuration, at a value of the host's choosing. GORM's own
  messages, `gorm info`, `gorm warning` and `gorm error`, are GORM's text with
  its data formatted in, `detail`: the error text GORM reports and, for a model
  the migrator cannot parse, the model value the caller handed over, with the
  reason. Where a record goes, in what format, from which level and with what
  masked is that logger's configuration and none of this module's to decide: an
  empty output list writes none, and a
  level above Info writes no statement of a `Debug` session, because GORM's
  Info, Warn and Error are written at slog's levels of those names and those
  statements are Info records. The messages, levels and attributes of the
  records are a fixed vocabulary the cases pin, because
  operators search the output for them and `internal/dbhost` counts the
  failed statements' records on a replica's output. The messages are
  fixed words and whatever varies is an attribute — the statement is
  `statement`, GORM's own text `detail` — because the log module's redaction
  judges the attributes of a record and not its message. The logger answers
  GORM's `ParamsFilter` with no values, so the text GORM hands `Trace` keeps its
  placeholders, and it writes a failed statement's error classes
  (`failureClasses`) in place of its error, whose text can quote a value. The
  guarantee does not rest on that redaction, whose rule set starts empty and
  which masks by a key or by a shape someone registered: a value GORM has filled
  into a statement's text is under no key and has no such shape.
  These groups of cases hold it. The logging case in `internal/dbsuite` runs on
  both engines in a copy of the test binary whose assembly has no log module, so
  that its records are the process default logger's and arrive on standard
  output, and reads the copy's two streams apart. Each statement it holds is
  written as exactly one record, with the level and message this module fixes,
  the engine's module name and a call site in the file that ran it; a
  statement that succeeds outside a `Debug` session is not written as a
  `statement` record; standard error carries no record of the logger; and
  neither stream carries a value any statement binds or reads. `logger_test.go`
  drives the logger over a recording handler and holds every record it writes
  to that vocabulary — its level, its message, the attributes
  of its kind and no others — and a failure's classes to their spelling.
  `logrouting_test.go` runs the module under the real log module writing JSON
  to a file and holds a statement that fails, one in a `Debug` session, a slow
  one and one that fails through `Scan` to one record each, from the delivered
  handle and from one built with `Open`, and what the log configuration decides
  — a level of warn or error, an empty `outputs`, a redaction rule someone
  registered — to the records it governs. When the context of a write GORM
  wraps in its default transaction ends before the COMMIT, database/sql rolls
  the transaction back itself and GORM's COMMIT or ROLLBACK answers
  `sql.ErrTxDone`; every handle this module opens makes that error match the
  context's error as well, its text unchanged (`installCanceledTxDone`), so the
  record treats it as any statement whose context was canceled or expired,
  unless the write had already failed for another reason. `internal/dbsuite`
  holds it on both engines, and `txdone_test.go` holds the errors it leaves
  alone.
- **A statement run through GORM's `Scan` finisher, `(*gorm.DB).Scan`, is
  written without its text.** The finisher swaps the handle's logger for GORM's
  recorder, whose `ParamsFilter` hands every value back, and gives the real
  logger the finished text through `Trace` alone, so the values are in it before
  this logger is asked anything: the dialect renders the text with its values
  whether or not a record is then written, and the record that is written drops
  the text. `Trace` recognises that call by its caller's
  run-time name (`scanFinisher`) and, when the finisher handed it a text, writes
  `withheldStatement` as the record's `statement` in the text's place, keeping
  the classes, the time, the rows and the call site; a `Scan` whose statement
  was never built, its handle having carried an error before the chain built
  one, hands over an empty text, and its record has no `statement`. Nothing else
  is recognised: `Row`, `Rows` and the generics API's `Scan` (`gorm.G[T]`, which
  runs through `Find`) swap no logger, and their statements are written with
  their placeholders. The recognition happens inside `Trace` and sets no GORM
  package variable, `logger.RecorderParamsFilter` included: those are shared by
  every handle in the process, a host's own among them. A GORM that renames the
  finisher leaves its statements written with their values, and nothing but the
  logging cases reports it. A logger put in front of this one is outside the
  guarantee: one that embeds `logger.Interface` without exposing
  `ParamsFilter`, as the logger GORM's migrator installs under `DryRun`
  (`printSQLLogger`) does and a host's `Session(&gorm.Session{Logger: …})`
  wrapper may, makes GORM fill the values into every statement it relays, and
  one that relays `Trace` from a method of its own is the caller `Trace` sees in
  the finisher's place; nothing in this repository installs either. The logging
  case in `internal/dbsuite` issues a refused `Scan` statement and one in a
  `Debug` session and holds both to the withheld text in place of the statement
  and the first to the classes of its refusal, GORM's sentinel and the engine's
  own code, which each engine's test hands in; `logger_test.go` holds each
  record of this path to its call site, its classes and the withheld text, with
  a `Row` statement as the control, a `Scan` that built no statement to a record
  without one, and the package to leaving `logger.RecorderParamsFilter` as GORM
  has it.
- **Some routes of GORM write without any handle's logger, and so ignore the
  log configuration and the redaction.** The schema parser reports a model it
  cannot parse, and a hook whose signature is mistyped, through the
  package-level `logger.Default`; the recorder GORM puts in the handle's place
  while `DB.Scan` runs hands its `Warn` and `Error` to `logger.Default` too (it
  writes from Warn up, so an `Info` is dropped there); and the migrator under `DryRun` prints the statements it would run with
  `fmt.Println`. These reach standard output through the standard library,
  outside `statementLogger`, so this logger is not the only way GORM writes
  there, and nothing here replaces or silences them: `logger.Default` is shared
  by every handle in the process, a host's own among them.
- **The logger judges a record before it builds one, and each method GORM calls
  finds the call site itself.** Each of them judges GORM's own level, then asks
  the held logger whether it writes the record's level, then reads the call
  site, and `Trace` calls `fc` for the statement last, so a record that is
  filtered out renders no SQL, except that a `Scan` has the dialect render its
  text, values included, before the logger is asked, and drops it (the boundary
  before this one). The level question is this logger's to ask: the
  record goes to the handler directly, and the log module's level layer does not
  judge a level again in `Handle`, so a record built without asking is written
  whatever level the log configuration sets. Every record carries the call site
  GORM's own logger reports — the first frame outside GORM's source — as its
  program counter, which a handler that adds the source to its output reads, and
  as the attribute `caller`, because the chain the log module assembles never
  adds the source. `utils.CallerFrame` skips the frame it is called from, so it
  is asked in the body of the method GORM calls and never in a helper: a helper
  would be the frame, and every record would name `logger.go`. `write` builds
  the record with `slog.NewRecord` over that frame's program counter plus one and
  hands it to the held logger's handler, because the logger's own methods would
  stamp the file of the call that made them. A frame's counter is that of the
  call instruction, while the counter a record carries is the return address
  `runtime.Callers` reports, one past it, and a handler resolving it with
  `runtime.CallersFrames` steps back one. The handler's error is dropped, and a panic in the handler chain
  behind the held logger is not caught: nothing else that writes a record through the
  same logger catches one. The context GORM hands over goes to the handler as it
  is, a nil one replaced by `context.Background()`. `logger_test.go`
  holds the order with a recording handler that, like the log module's level
  layer, does not judge a level in `Handle`: the held logger is asked only about
  what GORM's own level lets through, a record it will not write is neither
  rendered nor handed over, and one it will write is rendered after the
  question and before the delivery. It holds every record's program counter,
  resolved as a handler resolves it, to the line of the call that caused the
  record in `logger_test.go`, its `caller` to that same line, and neither to
  `logger.go`.
- **The requirement on the log capability is optional and stays declared, and
  every handle shares the logger `New` took up.** `NewModule` requires
  `*log.Logger` with `Optional` set, and neither half of that is to be dropped.
  Optional, because the database has to work in an assembly that never took
  logging in: the log module delivers `Logger` exclusively, so the closure does
  not take it in on the engine's behalf, and a hard requirement fails a command
  that names the engine and not the log module with `ErrMissingProvider` — the
  example hosts' `migrate` commands are such commands. Declared, because an
  assembly that did take it in has to have it constructed first: without the
  edge nothing orders `db.*` and `log`, ties go by module name, both engines
  sort ahead of `log`, and `New` looks for a logger before the log module has an
  instance. The lookup is then answered `ErrMissingProvider`, which is also how
  an absence reads, so `New` takes the fallback and the records of a host that
  configured logging go to the standard output of the process default logger,
  with nothing to say they should have gone elsewhere. Only that answer is an
  absence: `Spec.logger` returns any other failure of the lookup, two providers
  of the capability among them, with the module's name and `%w`, and the startup
  fails, and so does a provider whose `Named` gives no logger, with the
  module's name. The logger is taken up in `New`: `Prepare` runs before any module is
  constructed, so a lookup there finds only an instance a host supplied. The
  product keeps the logger, and `Open` hands it to the connection it builds
  rather than asking again, so a query moved to another database is written
  where the delivered handle's are, under the same module name; a product a host
  built with this module's own `New` in a registry of its own and supplied keeps
  that registry's logger, not the one the run it is supplied to delivers. The
  logger is mandatory: `newStatementLogger` panics on a nil one, which
  `logger_test.go` holds, and `openHandle` is handed one by both callers. A
  database that loses the edge still starts and still writes, only somewhere
  else, so nothing but the cases reports it. The descriptor cases hold
  `Requires` to exactly that one optional requirement, on the descriptor a
  `Spec` builds and on each engine's own module; `depsorder_test.go` holds the
  order `log`, the database module, then a module that requires the database;
  and `logrouting_test.go` holds the rest through a log provider the registry
  constructs, whose name sorts after the database's, because a supplied
  instance exists before any `New` runs and shows no order: the provider
  receives a failed statement's record under the database's own module name,
  `Named` is called once, a failed statement on a handle built with `Open` is
  written to the same logger, and two providers of the capability fail the
  startup with `ErrAmbiguousProvider`. The fallback is held twice: a host with
  no log module starts and delivers a working handle, and, in a copy of the
  test binary, writes its statements to standard output as one line each,
  stamped with the module's name, as does the logging case in
  `internal/dbsuite` on each engine.
- **Every wrap uses `%w`.** A `%v` leaves the text all but identical and makes
  the sentinel unreachable, which is the failure the note in `errors.go` exists
  to prevent; the error-chain cases hold each path to it.
- **The SQLite file operations stand outside the assembly** (`CheckIntegrity`,
  `Snapshot`). Each reads only the file name out of the locator and accepts
  only SQLite's default operating-system VFS (a locator naming another VFS is
  refused), applies none of its other parameters, opens one read-only connection
  of its own, installs no plugin, logs nothing, and closes the connection before
  it returns. The integrity check is offline: it never writes the database,
  creates no file beside a database that has no `-wal`, never rolls a hot
  journal back (it fails with `ErrHotJournal`), and promises nothing while
  another connection writes. A zero-length database is healthy and never opened:
  `CheckIntegrity` returns nil and `Snapshot` writes an empty target atomically.
  Two files are `ErrCorrupt` without being opened, and `Snapshot` writes nothing
  for them: a zero-length database beside a non-empty regular `-wal` file, and a
  non-empty file shorter than the 100-byte SQLite header with no hot journal
  beside it (a hot journal is reported first). SQLite's `unsupported file
  format` is `ErrCorrupt` too. The snapshot runs in one read transaction, so
  concurrent writers do not break it; it writes a temporary file in the target's
  directory, syncs it, renames it over the target and syncs the directory, and
  removes the temporary file on failure. A failure wraps at most one of the
  subpackage's sentinels `ErrCorrupt`, `ErrIO`, `ErrUnreadable` and
  `ErrHotJournal`, with the driver's error, if any, left in the chain; they are
  not entries of the root package's sentinel table. The driver's registered name
  stays unexported: a raw connection is `gorm.Open(sqlite.Dialector(dsn), …)`
  followed by `DB()`. `Snapshot` refuses a target that is a directory, the
  source itself, one of the source's `-wal`, `-journal` or `-shm`, or one with
  such a file beside it, before writing anything.

## How an engine contributes

A subpackage binds its driver, fixes its namespace, and registers the module this
package builds from its `Spec`. The connection, the plugins, the encryption, the
statement logging, the migration run and the release of the pool all stay here,
shared with every other implementation, so that no engine drifts from its
neighbour in the behaviour a host sees. The requirement on the log capability is
declared by `NewModule` for every engine, and no `Spec` field carries a logger.

```go
func init() { core.ProcessRegistry.Register(Module()) }

func Module() core.Module {
	return db.NewModule(db.Spec{
		ModuleName:          ModuleName,          // "db.sqlite"
		ConfigNamespace:     ModuleName,          // where this engine's items are mounted
		Dialect:             Dialect,             // also the migration subdirectory
		Dialector:           Dialector,           // the driver, and the only place it appears
		ConstraintViolation: constraintViolation, // the driver's unique and foreign key refusals
		Busy:                busy,                // the driver's lock-wait refusals; optional
		// ConnectionScoped only for an engine with locators private to one
		// connection; NewMigrationLock and DefaultMigrationLockTimeout only for an engine
		// that appears in multi-replica deployments; Exclusive only for an
		// engine whose database is a file a second process could open.
	})
}
```

The `ModuleName` the subpackage exports is also the name a host gives `Supply`
for an instance of this engine. The products of both engines are one type,
defined here, so a host that imports both names the module to say which of them
an instance belongs to.

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make test-race
make lint
make check
```

CI runs the segments of `make check` as parallel jobs. On this module alone:

```
go -C pkg/db build ./...
go -C pkg/db vet ./...
go -C pkg/db test ./...
go -C pkg/db test -race ./...
GOWORK=off go -C pkg/db build ./...   # the standalone leg, without the workspace
```

The SQLite cases need nothing beyond the Go toolchain: that driver is pure Go.
`sqlite/busywait_linux_test.go` is the one case that compiles on Linux only: a
run on another platform does not build it, and the CI runners are where it runs.
The PostgreSQL cases run against the server the repository's compose stack
brings up, with a database of its own per case, and they carry the `integration`
tag: a default run compiles none of them. An integration run that cannot reach
the server fails these cases rather than skipping them: they hold the gate on
the cross-process migration mutex, and a gate that silently skips where it is
meant to run is not a gate. `internal/dbhost` is the test host the multi-process cases build and run;
`pkg/internal/pgpool/pgtest` is the PostgreSQL fixture, shared with the key-value and
event modules' postgres backends; `internal/dbsuite` holds the
engine-neutral migration cases each engine's fixture is driven through, and the
constraint-refusal, refused-commit, concurrent read-then-write, connection and
logging cases each engine runs on the handle its module delivers.
`aftercommit_test.go` runs the after-commit cases on every fixture
`internal/dbsuite` hands it. The logging
case runs its statements in a copy of the test binary, which is how it reads
standard output apart from standard error; the white-box cases of the logger are
in `logger_test.go`, and the ones that run the module under the real log module
in `logrouting_test.go`. `pkg/internal/dbtest` delivers this module's
capability to other modules' tests, for the ones that exercise what an assembly
hands them.
