# pkg/changelog

The change log: a module appends facts to a named stream inside the
transaction that makes its write, and other modules read them back by position,
in commit order, keeping how far they have read in the same transaction as
their own writes. It sits beside the event bus and the transactional outbox and
goes through neither.

This package is the interface: `Log`, `Positions`, `Starter`, `KeyReader` and
`PositionReader`, the `Stream` resource a writing module declares, the
`Record`, `Entry` and `Page` data types, and the five sentinels
`ErrNoTransaction`, `ErrOtherDatabase`, `ErrUnknownStream`, `ErrBeforeFloor`
and `ErrStarted`. It registers no module. The module `changelog.db`, in the
`db` subpackage, delivers every capability exclusively; the `eventsource`
subpackage builds an MCP event source over one stream.
`docs/design/modules/changelog/design-changelog.md` gives the semantics, and its
Implementation status section says what exists in this tree.

The API is the package's godoc.

## Boundaries

- **This package imports GORM and the standard library, and nothing else.**
  Every module that writes or reads a stream imports it; such a module reaches
  the database through GORM already. A driver belongs to the implementation a
  host registers. The gate is `TestTheInterfacePackageCostsGORMAlone` in
  `deps_test.go`. It imports no package of the event bus, the outbox, the
  tenant capability or MCP.
- **Positions are per stream and visible in commit order.** Once a reader has
  read position n, no entry at or below n appears later. On PostgreSQL that
  holds only because an append keeps the stream's counter row locked until its
  transaction ends; a position taken from a sequence or an autoincrement column
  breaks it (ADR-changelog-commit-order). There is no order across streams.
- **`Append`, `StartAfter`, `Claim` and `Commit` refuse a nil session and one
  that is not in a transaction** (`ErrNoTransaction`): an append on the bare
  handle commits at once, whether or not the write it records does. `Read`,
  `Latest`, `ReadByKey`, `NewestByKey` and `Position` accept a session inside
  or outside a transaction, a read-only one included, and refuse only nil.
  `Position` creates no row and takes no lock, so it never waits for a
  reader's `Claim`; only `Claim` holds a reader's position. **Every method
  that takes a session refuses one from another connection pool**
  (`ErrOtherDatabase`).
- **A stream is declared once in the assembly**, by the module that writes it,
  as a `Stream` in its descriptor's `Resources`. Readers do not declare the
  streams they read. Every method that returns an error refuses an undeclared
  stream (`ErrUnknownStream`), and `Changed`
  returns an already closed channel for one, so the reader's next `Read`
  reports it.
- **A stream starts after an existing number only before it has ever been
  used.** `Starter.StartAfter` succeeds on a stream that has never been
  appended to or started (`Latest` is 0), setting `Latest` to `after`, leaving
  it as a stream whose first `after` entries retention removed: `Floor` is
  `after + 1` and the next `Append` returns `after + 1`. When `Latest` already
  equals `after`, it changes nothing and returns nil. Every other stream, one
  whose entries retention removed included, is refused with `ErrStarted`. It
  never lowers `Latest`, so positions stay contiguous from `Floor` to `Latest`.
- **`Read` past removed entries is an error, not a silent skip.** When
  `after < Floor - 1` it wraps `ErrBeforeFloor` and still sets `Page.Floor`, so
  the reader knows where the kept entries start; `after == Floor - 1` reads
  normally. `ReadByKey` decides it on the stream's floor too, so it reports
  removed entries of any key, including when none carried the key it reads.
- **A read by key compares `Key` byte for byte and nothing else.** It does
  not interpret `Key` and is not a tenant filter: the empty key matches the
  entries whose `Key` is empty, and a reader that splits by tenant puts the
  tenant in the `Key` convention it shares with the writer or looks at
  `Entry.Tenant`.
- **`Changed` is a hint.** A lost signal delays a reader and loses nothing;
  a reader reads now and then without one.
- **Every exported identifier here is an interface between modules.** A new
  method on `Log`, `Positions` or `Starter`, a new field on a data type, or a
  changed sentinel is a breaking change for every writer, reader and
  implementation. An operation only some hosts need is a capability of its
  own, as `Starter` is, rather than a method on `Log`.

## How a module writes and reads

A writing module declares its stream and requires the log:

```go
descriptor := core.Module{
	Name:      "orders",
	Requires:  []core.Requirement{{Token: (*changelog.Log)(nil)}},
	Resources: []any{changelog.Stream{Name: "orders.changes", Retention: 30 * 24 * time.Hour}},
}
```

It appends inside the transaction that makes its write, as the last statement
before the commit:

```go
err := database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
	if err := tx.Create(&order).Error; err != nil {
		return err
	}
	_, err := changes.Append(tx, "orders.changes", changelog.Record{Kind: "order.placed", Key: order.ID, Data: placed})
	return err
})
```

A reader requires both capabilities, and claims, reads, writes its own result
and commits its position in one transaction:

```go
err := database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
	pos, err := positions.Claim(tx, "billing.invoicer", "orders.changes")
	if err != nil {
		return err
	}
	page, err := changes.Read(tx, "orders.changes", pos, 100)
	if err != nil {
		return err
	}
	for _, entry := range page.Entries {
		if err := invoice(tx, entry); err != nil {
			return err
		}
	}
	return positions.Commit(tx, "billing.invoicer", "orders.changes", page.Next)
})
```

A host that moves a log it already numbers onto a stream requires `Starter`
and starts the stream once, before the first append, in the transaction that
moves the log, so its readers' numbers stay valid:

```go
err := database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
	var last int64
	if err := tx.Raw("SELECT COALESCE(MAX(id), 0) FROM order_notes").Scan(&last).Error; err != nil {
		return err
	}
	return starter.StartAfter(tx, "orders.notes", last)
})
```

## Running it

From the repository root, over every module in the workspace, `make test` and
`make test-race`; on this package alone:

```
go -C pkg test ./changelog/...
```
