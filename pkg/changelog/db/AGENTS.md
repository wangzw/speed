# pkg/changelog/db

The change log's implementation: it registers `changelog.db`, keeps the streams
other modules declare in three tables of the delivered database, appends and
reads entries and reader positions inside the caller's transaction, deletes
entries past their stream's retention, and wakes readers after a commit. It
delivers `changelog.Log`, `changelog.Positions`, `changelog.Starter`,
`changelog.KeyReader` and `changelog.PositionReader`, all exclusively.

The API is the godoc of `pkg/changelog` and of this package. The design is
`docs/design/modules/changelog/design-changelog-db.md`.

## Boundaries

- **This package imports no database driver.** It reaches PostgreSQL's
  notifications through `db.Listen`, which the database implementation
  subpackage serves with the driver it binds, so a SQLite-only host links no
  pgx. The gate is the import test in `deps_test.go`.
- **Every statement on the three tables is raw SQL.** Through a model, the audit
  capture would write a row for every append and read, and the tenant filter
  would narrow a table that holds every tenant's entries.
- **An append allocates its position by one upsert on the stream's counter row,
  inside the caller's transaction, and holds that row until the transaction
  ends.** That lock is the whole commit-order guarantee on PostgreSQL: taking
  the position any other way (a sequence, `MAX(pos)+1`, a separate transaction)
  lets a reader see position n+1 before n commits. A rolled-back append rolls
  the counter back, so positions are contiguous. On SQLite the counter update and
  the entry insert share one savepoint, so a failed append rolls both back even
  when the caller commits after ignoring the error; on PostgreSQL a failed
  statement aborts the transaction, so no savepoint is opened.
- **A start decides on the counter it locks.** `StartAfter`'s first statement
  is a write on the counter row (an insert at 0 when it is missing, a write of
  the same value when it is there) that returns the counter. It takes the row
  lock an append takes on PostgreSQL and the write lock on SQLite, so it runs
  after a concurrent append has committed or rolled back and returns the value
  that append left. The decision reads only that value: a stream with entries
  has a counter at least as high as its last entry, so no entry is read.
  Deciding on a counter read before the locking write would miss an append that
  commits in between.
- **The sweep deletes only a prefix of a stream.** Deleting by timestamp alone
  leaves holes, because the time is taken at append and the order at commit;
  `Read` relies on contiguity to detect that it fell below the floor between
  its two statements. `ReadByKey` does not rely on contiguity, since the
  positions it returns skip the other keys: it reads the floor again after its
  entries and reports `ErrBeforeFloor` when `after` is below that floor minus
  one.
- **`Append`, `StartAfter`, `Claim` and `Commit` refuse a session outside a
  transaction, and every method refuses a session on another connection
  pool.** The pool is
  compared, not the database a connection reaches; the rule is the outbox
  relay's. `Read`, `Latest`, `ReadByKey`, `NewestByKey` and `Position` accept
  a session outside a transaction, `db.Connection`'s pinned session included.
- **`Position` is a plain query that writes nothing.** It reads the reader's
  row without `FOR UPDATE` and without the insert `Claim` makes, so it runs in
  a read-only transaction, returns 0 for a reader with no row, and does not
  wait for a `Claim` another transaction holds on PostgreSQL.
- **Instants come from the database's clock**, so replicas whose clocks differ
  agree on what the retention cut-off is.
- **A bad or repeated `Stream` declaration fails startup.** The error wraps
  `ErrInvalidStream` or `ErrDuplicateStream`, this package's two sentinels;
  declarations are collected over the domain `db.Migrations` uses, the declaring
  set minus the participants that stood down, and checked for duplicates over
  the same set.
- **`Changed` is a hint.** Notifications on PostgreSQL, the in-process watcher
  on SQLite and the poll loop may each close a channel early or late; none of
  them is allowed to hold up an append, and no reader may depend on one alone.
- **Background routines start at the start stage and end at the stop stage**,
  and the listening connection is closed only after they end. Close stops what
  the stop stage never reached.
- **`Latest` and `StartAfter` need nothing the start stage starts.** The tables
  come with this module's `db.Migrations`, which the database module applies in
  its own `Migrate`, before any module that depends on this one runs its
  `Migrate`, and the declared streams are collected in `New`. A module that
  depends on this one may therefore call both in its own `Migrate`, for example
  to start a stream after the numbers of a log it moves there. The case in
  `migrate_stage_test.go` fails when either waits for `Start`.

## Running it

From the repository root, over every module in the workspace, `make test`,
`make test-race` and `make test-integration`; on this package alone:

```
go -C pkg test ./changelog/db/...
go -C pkg test -race ./changelog/db/...
go -C pkg test -tags integration ./changelog/db/...
```

The default build runs the cases on SQLite. The PostgreSQL cases carry the
`integration` tag and reach the shared server through
`pkg/internal/pgpool/pgtest`, each on a database of its own; they fail rather
than skip when nothing answers there.
