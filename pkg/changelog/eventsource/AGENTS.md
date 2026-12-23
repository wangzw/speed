# pkg/changelog/eventsource

Builds an MCP event source, an `events.Source` of `pkg/mcp/events`, over one
stream of the change log, so a module whose events are change-log entries does
not write the source contract's rules itself. The package registers no module
and delivers no capability.

The API is the package's godoc. The design is the adapter section of
`docs/design/modules/changelog/design-changelog.md`; the decision is
`docs/adr/adr-changelog-event-source.md`.

## Using it

In `Init`, resolve `changelog.Log` and, as an optional requirement,
`events.Registry`. Build the source with `New`, giving it the log, the database
handle the change log lives on, the stream name and an `Open` function, and
register it under the event type's name. `Open` runs once per subscription: it
parses the arguments, refusing bad ones with an error that wraps
`events.ErrInvalidArguments`, and returns the `Match` that decides, entry by
entry, whether the subscription sees it and what event it becomes.

## Boundaries

- **The cursor is the decimal log position.** An event's ID is that position
  unless `Match` gives one. A store restored from a backup reuses positions, and
  a client drops an ID it has seen; a module that must survive a restore gives
  IDs that do not repeat.
- **The adapter decides nothing about access.** It does not filter by account or
  tenant, and never compares `Entry.Tenant` with the caller. `Match` is the only
  filter, so a source must filter by tenant and recipient in its `Match`: an
  entry `Match` shows to a caller it does not belong to is sent to that caller.
- **Each log call runs in a read-only transaction of its own on the given
  handle**, ended before `Match` is called, so `Match` may read the module's own
  tables, also on a pool of one connection. The handle must be the database the
  change log is on; any other makes every read fail.
- **It never reports an ended source and has no byte budget.** A source that needs
  either implements `events.Stream` itself.
- **Imports: the standard library, `pkg/changelog`, `pkg/mcp/events` and GORM.**
  `deps_test.go` holds this. Neither `pkg/mcp/events` nor `pkg/changelog` imports
  this package.

## Running the tests

`go -C pkg test ./changelog/eventsource` from the repository root.
`env -C pkg golangci-lint run ./changelog/eventsource/...` lints it.
