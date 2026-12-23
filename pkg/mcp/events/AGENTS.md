# pkg/mcp/events

The interface a module offers events to agents through. A module declares each
kind of event as a `Type` in its `Resources` and registers a `Source` for it; the
MCP server side calls the source. The package registers no module and holds no
implementation.

The API is the package's godoc. What a source guarantees is in the comments of
`Source`, `Stream` and `Page`.

## Offering events

Declare the type, and `Registry` as an optional requirement:

```go
core.Module{
	Requires: []core.Requirement{{Token: (*events.Registry)(nil), Optional: true}},
	Resources: []any{events.Type{
		Name:        "orders.order_shipped",
		Description: "An order of the caller was shipped.",
		Servers:     []string{"agent"},
		Arguments:   json.RawMessage(`{"type":"object"}`),
		Payload:     json.RawMessage(`{"type":"object","properties":{"order":{"type":"string"}}}`),
		Guard:       "orders.listOrders",
	}},
}
```

In `Init`, resolve `events.Registry` and register the source under the type's
name. Where no module delivers the registry, `core.Resolve` returns
`core.ErrMissingProvider`: skip the registration and carry on.

`Arguments` and `Payload` may be generated from Go types instead of written by
hand: `pkg/internal/openapigen.EventSchema` inside `pkg`, `pkg/mcp/eventsgen.Schema`
outside it. A generation test writes each schema to a committed JSON file and
fails when the file drifts; the module embeds the files with `go:embed`. Nothing
checks a payload against `Payload` when it is sent.

A client may pass only the arguments the type's `Arguments` declares, in its
`properties`; any other property is refused before the guard runs, so a schema
without `properties` takes `{}` only.

## Boundaries

- **This package imports the standard library and nothing else.** Every module
  that offers events imports it. An import of `pkg/mcp` or of the MCP Go SDK
  would put the SDK into the closure of each of them. `deps_test.go` holds this.
- **It is not the event bus.** `pkg/event` delivers a fact to the modules that
  subscribe and keeps no history a subscriber can read back. A source here reads
  events back from a position. A module may use a bus event as the signal behind
  `Stream.Changed`, never as the only copy of the event.
- **A source reads from storage that outlives the process.** A client comes back
  after a restart with the cursor it had. A cursor that dies with the process
  loses the events in between. A module whose events are entries of a change-log
  stream builds its source with `pkg/changelog/eventsource` instead of writing
  one; that package lives outside this one because it imports `pkg/changelog`
  and GORM.
- **A source does not decide who may subscribe.** `Type.Guard` names an existing
  read operation, and its endpoint's whole chain decides. The protocol side
  refuses with invalid params an argument that `Arguments` does not declare, by
  exact name, so `Open` gets only the declared properties; the guard sees the
  ones named like its own parameters, and a declared argument it has no
  parameter for may only narrow what the guard allows, never point at something
  the guard did not judge. A source still limits what it reads to the `Caller`
  it was given, where the events belong to an account or a tenant.
- **A source's contexts carry the subscription request's values.** `Open`'s ctx
  descends from the `events/stream` request's context after the chain of the
  endpoint the MCP server is mounted on: it holds every value that chain and
  the entry module put there (the identity, the logger, the drain signal, what
  the host's own middleware stored) and ends when the subscription ends. The
  ctx of `Latest` and `Read` descends from it, holds the same values and adds a
  limit of its own; `Written`'s holds the same values too, though the end of the
  subscription does not cancel it. The values are fixed when the subscription
  opens and are not refreshed, and what the guard endpoint's chain establishes
  during a guard replay is not among them. A host without accounts or tenants
  recognizes the subscriber from them in `Open`, and a source learns that the
  service drains from `http.Draining` on `Open`'s ctx.
- **A page with `Truncated` carries no events.** The caller first gives the client
  the page's `Cursor` and then sends events. With events in the page, the client
  would hold a position after events it has not received, and a broken connection
  would lose them.
- **An end reason is sent to the subscriber.** `Ended(reason)` wraps `ErrEnded`,
  so every rule for `ErrEnded` holds for it, and the protocol side writes
  `reason` as it is into the `-32023`'s `data.reason`. Give a short code from a
  vocabulary the host documents, never an error text or anything about another
  account. A reason past 256 bytes, not UTF-8 or holding a control character is
  left out. An empty reason or `about:blank` sends no `data`.
- **Keep an event well under 32 KiB.** opencode puts the payload and the user's
  prompt into one text for the model and drops the event when that text exceeds
  32 KiB. It does not ask for the event again. `mcp.max-event-bytes`, 1 MiB by
  default, does not catch this.
- **A change to an exported identifier is breaking**, also for hosts outside this
  repository that implement `Source` and `Stream`. A new method on either
  interface breaks every implementation, so a capability added later comes as an
  optional interface a `Stream` may implement, found by a type assertion:
  `Rechecker` asks for a guard run at once, `WriteReporter` hears which events
  of a page were written.
- **Written is not received.** `Written` reports the events whose message was
  handed to the connection and flushed. The client may still lose them, and
  after it subscribes again from an earlier cursor the same event is written and
  reported once more. Do not build acknowledgement on it.

## Running the tests

`go -C pkg test ./mcp/events` from the repository root.
`env -C pkg golangci-lint run ./mcp/events/...` lints it.
