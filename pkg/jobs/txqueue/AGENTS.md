# pkg/jobs/txqueue

The transactional queue: a job submitted in the transaction of the write it
belongs to is written on the caller's own session, commits or rolls back with
that transaction, and is claimable only after it commits. It is a capability of
its own inside the jobs directory.

This package is the interface: `Queue`, whose one method writes a job on a GORM
session, and the two sentinels it refuses a session with. It registers no
module. The implementation is `jobs.db` (`pkg/jobs/db`), which delivers
`(*txqueue.Queue)(nil)` exclusively, alongside `jobs.Queue` and
`jobs.Handlers`.

The API is the package's godoc.

## Boundaries

- **This package imports the jobs root package and GORM, and nothing else.**
  A caller that enqueues in its own transaction writes in the delivered
  database already, so it has both. Storage and the tenant roster belong to the
  module that delivers the capability. The gate is
  `TestTheInterfacePackageCostsTheJobPackageAndGORMAlone` in `deps_test.go`. The
  jobs root package, for its part, never imports this one.
- **The row is written on the caller's session, never on a connection of its
  own.** That is the whole promise: the row commits or rolls back with the
  caller's own statements. A row written through the delivered handle instead
  outlives a rollback, and on SQLite it waits for the write lock the caller's
  transaction holds.
- **`EnqueueTx` refuses a session that is not in a transaction, and a
  transaction begun on another connection pool.** A transaction whose statement
  or context is nil is refused as not in a transaction. Loosening the first
  lets a caller hand in the handle it opened its transaction on, and the row
  commits at once. Loosening the second writes rows into a database the queue
  in this assembly does not claim from. The pool is compared, not the database
  a connection reaches.
- **The tenant comes from `tx`'s context, not from a `Task` field.** A context
  with no tenant is refused with `tenant.ErrNoTenantInContext` and nothing is
  written.
- **The sentinels belong to the interface package, and a caller judges them
  with `errors.Is`.** The delivering module answers these identities rather
  than sentinels of its own; wrapping errors keeps the identity with `%w`.

## How a module enqueues in its transaction

A module requires `(*txqueue.Queue)(nil)` and passes the transaction it already
opened:

```go
err := database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
	if err := tx.Create(&deal).Error; err != nil {
		return err
	}
	_, err := enqueuer.EnqueueTx(tx, jobs.Task{Type: "deal.won", Payload: won})
	return err
})
```

The job row is invisible to a claim until the transaction commits, and a
sleeping claim loop notices it within `poll-interval`; no commit hook nudges the
loop.

## Running it

On this package alone, from the repository root:

```
go -C pkg test ./jobs/txqueue/...
```

The cases run no database: they load the package's dependency face and check
the sentinels.
