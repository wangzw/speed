# pkg/notification/inbox

The in-app inbox module, registered as `notification.inbox`: it holds one
account's in-app message rows and their listing, unread count and marking-read,
and it mounts the inbox routes under `/api/v1/notifications`. It delivers two
capabilities exclusively: `notification.Inbox`, and `inboxtx.Writer`, which
writes a row inside the caller's transaction.

The descriptor declares the static feature `notification.inbox`, present whenever
the module is in force.

The interface packages are `pkg/notification` and `pkg/notification/inboxtx`;
this package is the implementation and registers the module. The API is the package's godoc, and the capability's is
the godoc of `notification.Inbox` in the interface package.

## What it does and does not do

A message row is written through `notification.Inbox.Write`. Within the
capability the delivery pipeline is its one caller; a host with no accounts or
tenants calls it directly, under the one tenant it registers (the design's
Dependencies section). A host also writes a row inside its own transaction
through `inboxtx.Writer.WriteTx`. The HTTP surface reads rows out and
marks them read; it never writes a message row. The title and body of a row are
rendered before they arrive: rendering, channel choice and outbound delivery
belong to the delivery module. This module holds no client connection: it offers
new messages as the MCP event `notification.inbox.message_created`, and `pkg/mcp`
serves the subscriptions.

It is deliberately narrow:

- **No permission point.** Its routes carry no permission gate of their own; who
  may read a recipient's inbox is the host's authorization decision. The handler
  reads the caller's identity only to know whose inbox is being read.
- **No notification-type checking.** A `type_key` is stored as given; whether it
  is declared is the taxonomy consumption point's question, not this one's.
- **No read-time rewrite.** `read_at` moves from empty to one instant and is
  never rewritten, so a first-read timestamp is stable. The HTTP surface changes
  that column alone. The message view declares `read_at` nullable: an unread row
  answers `null`, while `created_at` is always present, and every instant is a
  UTC ISO 8601 string ending in `Z` (ADR-api-time-format).

## Boundaries

- **A row is tenant-scoped.** The `in_app_messages` table embeds the tenant
  convention (`tenant.Model`), so its key leads with `tenant_id` and the roster
  module's filter scopes, fills and checks every statement this module issues
  through the model path. The tenant comes from the context, never from an
  argument; a statement with no tenant in the context is refused, and a write
  under it lands nothing. The recipient is passed explicitly — delivery has no
  request path and knows its own recipient, and a route reads the recipient from
  the identity.
- **`Write` is idempotent on the dedupe key.** The row is inserted under the
  unique `dedupe_key` index with `ON CONFLICT DO NOTHING`; a key already held
  writes nothing and the row already there is returned instead, so a repeat lands
  one row and publishes no second event. The dedupe key already carries the
  tenant, so one global unique index is enough. An empty recipient or an empty
  dedupe key is refused with `notification.ErrInvalidRequest`, with nothing
  written.
- **The row commits before the event.** `Write` inserts the row and appends
  its change-log record in one short transaction of its own, and publishes
  `notification.inbox.created` after it commits, outside any transaction. A publish that fails does not roll the row back and
  does not reach the caller; a missing bus publishes nothing and the row still
  lands. The event is an acceleration and never a correctness dependency — a
  consumer that has to be sure reads the row back.
- **`WriteTx` writes inside the caller's transaction.** It runs the same insert
  and append on `tx`'s own session under `tx`'s context, opens
  no transaction and commits nothing, so the row commits or rolls back with the
  caller's statements. The tenant comes from `tx`'s context. A session not in a
  transaction is refused with `inboxtx.ErrNoTransaction` and one on another
  connection pool with `inboxtx.ErrOtherDatabase`, by the criteria
  `txqueue.Queue.EnqueueTx` uses; an assembly with a bus and no outbox is
  refused with `inboxtx.ErrNoOutbox`. All three refusals come before any
  statement. A new row stages its created event through the outbox; a repeat of
  a dedupe key reads the existing row back in the same transaction, appends
  nothing and stages nothing. After a statement fails, PostgreSQL has aborted
  the caller's transaction, and the caller rolls it back.
- **Appends to the stream serialise the inbox's writes.** On PostgreSQL an
  append holds the stream's counter row until its transaction ends, so a caller
  that keeps its transaction open after `WriteTx` holds up every other inbox
  write, the delivery pipeline's included. Call `WriteTx` last, just before
  commit.
- **`MarkRead` writes only an unread row and answers one not-found.** The
  statement is conditional on `read_at IS NULL`, so it never rewrites a
  first-read timestamp. When it matches no row the recipient's own range is read
  for the identifier: a row that is there is one already read — a successful
  no-op that writes nothing — and one that is not there is an unknown identifier,
  another recipient's or another tenant's, all answered with the same
  `notification.ErrMessageNotFound` so no existence leaks.
- **`ReadAll`'s idempotency is the predicate.** Its statement is `WHERE
  recipient_user_id = ? AND read_at IS NULL`. A repeat matches nothing and
  returns zero, and an already-read row keeps its first-read timestamp. Whether a
  row is expired is not part of the predicate: an expired row is still marked
  read until the purge deletes it; after that its identifier answers
  `notification.ErrMessageNotFound` like any unknown one.
- **`List` and `UnreadCount` hide expired rows.** The judgement is `expires_at
  IS NULL OR expires_at > <now>`: an expired row is not listed and not counted.
  The listing's only filter is `group`; its order is fixed as `created_at DESC,
  id DESC`, so two rows written in one instant keep a stable order across pages;
  and `Total` is the number the filter matches, without the page bound.
- **`Write` stores the expiry it is handed.** `Message.ExpiresAt` lands in
  `expires_at` as milliseconds; nil never expires. A value not later than the
  write instant, compared in milliseconds, is refused with
  `notification.ErrInvalidRequest` and nothing is written. The expiry check
  comes before the dedupe lookup, so a repeat carrying such an expiry is refused
  too; otherwise a repeat on a held dedupe key returns the held row, its expiry
  included. The `Message` that
  `Write` and `List` return carries the row's expiry; the route view and the
  MCP event payload do not.
- **Expired rows are purged after a grace period, on every replica.** With
  `purge-after` above zero, `Start` runs a background loop: one pass at once,
  then one every `purge-interval`. A pass deletes the rows whose `expires_at` is
  set and not later than now minus `purge-after`, at most 1000 rows per
  statement, each statement committed on its own, until a statement deletes
  fewer or 100 statements have run. The statements run under
  `tenant.CrossTenant`, written at the call site, because one pass covers every
  tenant. A failed statement logs a `Warn` and ends the pass, and the next pass
  tries again. Replicas do not coordinate: a repeated delete matches nothing.
  `Stop` cancels the pass and waits for the loop to return until its context
  ends, then writes a `Warn` and stops waiting. A row without `expires_at` is
  never purged.
- **The group column is a reserved word.** The migration quotes it (`"group"`)
  and the model reaches it through GORM's builder, which quotes it in turn; a
  raw statement naming it has to quote it too.
- **The HTTP surface writes nothing.** The four routes read, count and mark read;
  none calls `Write`.
- **The table name is one constant in three places.** `tableName`, the two
  migration files and the read-back statements all have to agree.
- **An MCP event is read from the change-log stream, never from the bus
  event.** The source reads records after a position and then reads the row of a
  matching record, so a message written while nobody was subscribed, or while
  the process was down, is still given. `notification.inbox.created` does not
  wake the source; the change log's `Changed` signal does.
- **The position is the change-log position of the row's record.** Every
  write appends a record to the `notification.inbox` stream of the change log
  in the transaction that writes the row, and the source is built on that
  stream with `pkg/changelog/eventsource`. Positions become visible in commit
  order, so a row that commits later always lies after a position already
  read, and a row is given as soon as its transaction commits, with no delay.
  The cursor, truncation and time-floor rules are the adapter's; this module
  gives only `Open` and `Match`. A row written while no change log was
  assembled has no record and is never given; it stays in the inbox.
- **`Match` filters by tenant and recipient itself.** The adapter filters
  nothing. `Match` shows a record only when its `Kind` is the created event,
  its `Tenant` is the subscription's tenant and its `recipient_user_id` is the
  subscriber's account, and only then reads the row by the record's `Key`
  under that tenant. A row that is gone, filed under another group or expired
  is not shown, and the cursor moves past it.
- **A position in another format is unknown.** A cursor of the earlier
  `<millis>:<id>` format is not read: reading starts over and the page is
  truncated. So is a position beyond the stream's latest, as after a restore
  from a backup.
- **A read scans the whole stream after the cursor.** Every tenant's inbox
  writes share the one stream; `Match` drops the records of other tenants and
  recipients before any row is read, and one read asks the log for at most 10
  pages.

## Dependencies

The database and the tenant roster are hard requirements — the table lives in the
delivered database, and the roster is what installs the statement filter. The
event bus, the logging capability, the HTTP entry point, the MCP event registry,
the change log (`changelog.Log`) and the outbox (`outbox.Outbox`) are optional and
are declared as such: without a bus no created event is published, without
logging the records reach the process default logger, without an entry point
the routes are not mounted, and without a registry no MCP event source is
registered. Without a change log a write appends nothing and its row is never
given as an MCP event; an assembly with the MCP event registry and no change
log fails in `Init`, because the event source reads the change-log stream. Without an outbox, `WriteTx` refuses with
`inboxtx.ErrNoOutbox` when a bus is assembled and writes without an event when
none is. Both capabilities are delivered exclusively, so a second provider fails
the startup.

It imports the authentication interface package for one thing: the package-level
`authn.FromContext`, which reads the caller's identity off the request context.
That is a context access, not a construction-time dependency, so the module
declares no requirement on the authentication capability.

It imports `pkg/mcp/events`, which is the standard library alone, and never
`pkg/mcp`: the MCP Go SDK would enter the closure of every binary that assembles
the inbox. A test holds the closure to that.

## Configuration

The module's input items are mounted under its own namespace, `notification.inbox`
(the module name). It accepts three:

- **`endpoints`** (a list of strings, primary source): the listening endpoints the
  inbox routes are mounted on, by the entry point's own names. Concrete names
  only — the name that stands for every endpoint is refused, because it would put
  the routes on the public endpoints where no gateway guards them. The list is a
  set: a name written twice is refused, and an empty name is refused.
- **`purge-after`** (a duration, default `0`): how long a row is kept after it
  expires before the purge deletes it. Zero turns the purge off and starts no
  loop; a negative value fails the startup naming the key.
- **`purge-interval`** (a duration, default `1h`): the time between two purge
  passes. Zero or a negative value fails the startup naming the key, whether or
  not the purge is on. Both are read once at startup, so a change needs a
  restart.

The endpoint list is read only when the HTTP entry point is present, and then it
is required: a router present with an empty list fails the startup naming the
key, rather than silently mounting nothing. A command with no entry point mounts
nothing and reads no endpoint list.

## Routes

Under the fixed base path `/api/v1/notifications`, with no permission gate. The
handler reads the caller's identity from the request context; no identity is a
401.

| Method and path | Answer |
|---|---|
| `GET /api/v1/notifications/messages` | 200, `{"messages": [Message...], "total": N}`; `group` filters, `limit` defaults to 50 and is refused outside 0..200, a negative offset is refused, all whole |
| `GET /api/v1/notifications/messages/unread-count` | 200, `{"unread": N}` |
| `POST /api/v1/notifications/messages/read-all` | 200, `{"read_count": N}` |
| `POST /api/v1/notifications/messages/:message_id/read` | 204, no body; 404 for a message this recipient cannot see |

A refused request writes a problem-details object whose `type` is under
`urn:speed:notification:` — `bad-request` for a request whose shape cannot be
read and `message-not-found` for a message this recipient cannot see. A database
that could not answer is a 503 with no problem type; its cause stays in the log.

## The event

`EventInboxCreated` (`notification.inbox.created`) is published after every
committed row: `Write` publishes it on the bus after its transaction commits,
and `WriteTx` stages it through the outbox, which publishes it after the caller
commits. Its payload is the closed set `Created`:
`{message_id, tenant_id, recipient_user_id, type_key}`.

Every new row also appends one record to the change-log stream `ChangeStream`
(`notification.inbox`), declared in `Resources` with no retention: `Kind` is
`notification.inbox.created`, `Key` is the message identifier, `Tenant` is the
row's tenant, and `Data` is the `Created` payload as a JSON object. The module
name, the configuration key, the route paths, the event type name and its
payload fields, the stream name and its record fields, and the problem `type`
prefix are all host-visible surfaces.

## The MCP event

`notification.inbox.message_created` is declared as an `events.Type` in
`Resources` and offered on the MCP server `agent`, like the module's tools. Its
guard is `notification.inbox.listMessages`: who may list the inbox may subscribe
to it. The one argument is `group`, with the meaning it has for the guard. The
payload is the message as the listing shows it, without `read_at`; the event's
identifier is the message's. A subscription covers the caller's account in the
tenant its token is bound to. A read message is given like any other, an expired
one is not. The name, the argument and the payload fields are host-visible
surfaces: a field may be added, and an incompatible change takes a new event name.

Register a source only in `Init`; it is built with `eventsource.New` over
`ChangeStream`. A subscription wakes on the change log's `Changed` signal for
that stream: on PostgreSQL every replica receives it once the writing
transaction commits, on SQLite the writing process does, and `changelog.db`'s
poll covers a lost signal. Every inbox write wakes every open subscription on
the replica, and each reads and filters; the bus event is not used for waking.

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make test-race
make lint
make check
```

This module on its own:

```
go -C pkg build ./notification/inbox
go -C pkg test ./notification/inbox
go -C pkg test -race ./notification/inbox
env -C pkg golangci-lint run ./notification/inbox/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.

The cases drive a real assembly — the database module, the logging module, the
roster module, the change-log module and this one — over SQLite and over
PostgreSQL, the latter on the
server the compose stack brings up through `pkg/internal/pgpool/pgtest`. The
PostgreSQL leg carries the `integration` tag, so a default run compiles none of
it, and fails rather than skips when nothing answers there. Each case enters its tenant
through the roster and acts through the delivered `notification.Inbox`. The route
cases mount the module's own route set on a real gin engine and drive it with an
identity in the request context.

One external case (package `inbox_test`) assembles the shape the design gives a
host with no accounts or tenants: the HTTP entry point, the authentication
gateway with a host verifier claiming its own `Authorization` scheme, the roster
with one tenant, header tenant resolution, the in-process bus, the MCP module,
the change-log module and this one. It drives the routes, a tool call and an MCP
event subscription over a loopback listener. It imports `pkg/mcp` in its test
binary alone, which the dependency closure check does not read.
