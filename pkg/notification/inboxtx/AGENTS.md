# pkg/notification/inboxtx

The transactional inbox writer: an in-app message written in the transaction of
the write it belongs to lands on the caller's own session, commits or rolls back
with that transaction, and is announced only after it commits. It is a
capability of its own inside the notification directory.

This package is the interface: `Writer`, whose one method writes a message on a
GORM session, and the three sentinels it refuses a call with. It registers no
module. The implementation is `notification.inbox` (`pkg/notification/inbox`),
which delivers `(*inboxtx.Writer)(nil)` exclusively, alongside
`notification.Inbox`.

The API is the package's godoc.

## Boundaries

- **This package imports the notification root package and GORM, and nothing
  else.** A caller that writes in its own transaction writes in the delivered
  database already, so it has both. Storage, the change log, the outbox and the
  tenant roster belong to the module that delivers the capability. The gate is
  `TestTheInterfacePackageCostsTheNotificationPackageAndGORMAlone` in
  `deps_test.go`. The notification root package never imports this one.
- **The row is written on the caller's session, never on a connection of its
  own.** That is the whole promise: the row, its change-log record and its
  staged event commit or roll back with the caller's own statements.
- **`WriteTx` refuses a session that is not in a transaction, a transaction
  begun on another connection pool, and an assembly with a bus and no outbox.**
  The first two follow `txqueue.Queue.EnqueueTx`: a transaction whose statement
  or context is nil is refused as not in a transaction, and the pool is
  compared, not the database a connection reaches. The third keeps a write from
  silently losing the push hint a bus would carry. Every refusal comes before
  any statement and writes nothing.
- **The tenant comes from `tx`'s context.** A context with no tenant is refused
  by the tenant filter and nothing is written.
- **Dedupe and validation follow `notification.Inbox.Write`.** The same dedupe
  key lands one row; a repeat returns the row already there, appends nothing and
  stages nothing. An empty recipient or dedupe key is refused with
  `notification.ErrInvalidRequest`.
- **The sentinels belong to the interface package, and a caller judges them
  with `errors.Is`.** The delivering module answers these identities rather than
  sentinels of its own; wrapping errors keeps the identity with `%w`.

## How a module writes a message in its transaction

A module requires `(*inboxtx.Writer)(nil)` and passes the transaction it already
opened, calling `WriteTx` last, just before commit, because on PostgreSQL the
append it makes holds up every other inbox write until the transaction ends:

```go
err := database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
	if err := tx.Create(&deal).Error; err != nil {
		return err
	}
	_, err := writer.WriteTx(tx, ownerID, notification.Message{
		TypeKey: "deal.won",
		Title:   title,
		Body:    body,
	}, "deal.won:"+deal.ID)
	return err
})
```

The message is invisible to the inbox's readers until the transaction commits.

## Running it

On this package alone, from the repository root:

```
go -C pkg test ./notification/inboxtx/...
```

The cases run no database: they load the package's dependency face and check
the sentinels.
