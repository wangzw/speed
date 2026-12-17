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
  loses the events in between.
- **A source does not decide who may subscribe.** `Type.Guard` names an existing
  read operation, and its endpoint's whole chain decides. The protocol side
  refuses with invalid params an argument that `Arguments` does not declare, by
  exact name, so `Open` gets only the declared properties; the guard sees the
  ones named like its own parameters, and a declared argument it has no
  parameter for may only narrow what the guard allows, never point at something
  the guard did not judge. A source still limits what it reads to the `Caller`
  it was given, where the events belong to an account or a tenant.
- **A page with `Truncated` carries no events.** The caller first gives the client
  the page's `Cursor` and then sends events. With events in the page, the client
  would hold a position after events it has not received, and a broken connection
  would lose them.
- **Keep an event well under 32 KiB.** opencode puts the payload and the user's
  prompt into one text for the model and drops the event when that text exceeds
  32 KiB. It does not ask for the event again. `mcp.max-event-bytes`, 1 MiB by
  default, does not catch this.
- **A change to an exported identifier is breaking**, also for hosts outside this
  repository that implement `Source` and `Stream`. A new method on either
  interface breaks every implementation.

## Running the tests

`go -C pkg test ./mcp/events` from the repository root.
`env -C pkg golangci-lint run ./mcp/events/...` lints it.
