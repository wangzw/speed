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
`events.ErrInvalidArguments`, and returns a `Subscription` whose `Match`
decides, entry by entry, whether the subscription sees it and what event it
becomes. `Open`'s ctx ends when the subscription ends and may carry work tied
to it; release what `Open` builds for the subscription in the `Subscription`'s
`Close`.

To have the guard run again at once, for example when the caller's access may
have changed, set the `Subscription`'s `Recheck`; to hear which events were
written to the subscriber, set its `Written`. Both belong to that subscription
alone, usually as closures over what `Open` built for it, so the subscriptions
of one source may differ. A stream implements `events.Rechecker` only when its
`Recheck` is set and `events.WriteReporter` only when its `Written` is set.
`Written` may be called after `Open`'s ctx has ended, with the page that was
being written when the subscription ended. The `Subscription`'s `Close`, when
set, is called by the stream's `Close`, once and after every `Written` call has
returned, so it is where the subscription's state is released; a subscription
the source refuses has no stream, and its `Close` is never called. Several
subscriptions may be handed the same recheck channel, as long as a channel is
replaced only once it is closed: each subscription holds the channel its last
`Recheck` call returned.

## Boundaries

- **The cursor is the decimal log position.** An event's ID is that position
  unless `Match` gives one. A store restored from a backup reuses positions, and
  a client drops an ID it has seen; a module that must survive a restore gives
  IDs that do not repeat.
- **After a restore, a cursor above the restored `Latest` skips new entries
  once they reach it.** A database restored from an older backup, or rebuilt
  empty, numbers new entries from its `Latest` plus one, reusing positions. A
  client whose cursor c is above that `Latest` gets a truncated page, and reads
  again from before the floor, only if it reads before the new entries reach
  c. Once they have, c is no longer above `Latest`: the read goes on after c,
  and the new entries from the restored `Latest` plus one to c count as read
  and are never delivered. The adapter cannot tell the two cases apart. A host
  that must not lose these entries makes its clients subscribe again from the
  start or from a time after a restore.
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
- **Do not wrap a stream it opens to add an optional interface.** A wrapper has
  only the methods its author wrote, so it hides every optional interface the
  adapter's stream implements, now or later. A `Subscription`'s `Recheck` and
  `Written` add `events.Rechecker` and `events.WriteReporter`.
- **Imports: the standard library, `pkg/changelog`, `pkg/mcp/events` and GORM.**
  `deps_test.go` holds this. Neither `pkg/mcp/events` nor `pkg/changelog` imports
  this package.

## Running the tests

`go -C pkg test ./changelog/eventsource` from the repository root.
`env -C pkg golangci-lint run ./changelog/eventsource/...` lints it.
