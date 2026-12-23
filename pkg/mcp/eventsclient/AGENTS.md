# pkg/mcp/eventsclient

A client of the MCP events extension (`REF-mcp-events` in
`docs/references.md`), for a host's tests: it lists the event types a server
offers and subscribes to one. It evolves with the server in `pkg/mcp`, which
answers with this package's constants, so a host does not hand-write the
protocol. The API is the package's godoc; the contract is
`docs/design/modules/design-mcp.md`, "导出包 `pkg/mcp/eventsclient`".

## Using it

```go
c := &eventsclient.Client{
	URL:    base + "/mcp/agent",
	Header: http.Header{"Authorization": {"Bearer " + token}},
	Info:   eventsclient.Implementation{Name: "host-tests", Version: "1"},
}
sub, err := c.Stream(ctx, eventsclient.StreamRequest{Name: "orders.order_shipped"})
if err != nil {
	return err
}
defer sub.Close()
for {
	frame, err := sub.Next()
	if errors.Is(err, io.EOF) {
		break
	}
	if err != nil {
		return err
	}
	if event, ok := frame.(eventsclient.Event); ok {
		handle(event.ID, event.Data)
	}
}
```

A refusal before the subscription opens is a `*RPCError` (a JSON-RPC error,
with its HTTP status) or an `*HTTPError` (any other answer, such as the
gateway's 401); take either with `errors.As`.

## Boundaries

- **This package imports the standard library and nothing else.** `pkg/mcp`
  imports it for the wire constants, and a host's tests import it; the SDK or
  `pkg/mcp` in its closure would reach both. `deps_test.go` holds this.
- **The constants are the server's.** A change to the wire form changes this
  package and `pkg/mcp` in the same commit, and `pkg/mcp`'s conformance test
  drives the server through this client.
- **It keeps no state across subscriptions.** Reconnecting, deduplicating by
  event id, saving the cursor and judging a missed heartbeat belong to the
  caller.
- **A change to an exported identifier is breaking**, also for hosts outside
  this repository.

## Running the tests

`go -C pkg test ./mcp/eventsclient` from the repository root; the cases serve
the protocol from an `httptest` server on a loopback port 0.
`env -C pkg golangci-lint run ./mcp/eventsclient/...` lints it.
