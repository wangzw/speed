# pkg/mcp

The MCP module: it mounts a named MCP server on an endpoint at a path and
answers the MCP protocol over it. It delivers `events.Registry`, exclusively, so
a requirement on it pulls this module into no command. It registers the module
named `mcp`.

A host names it in a command; a module imports it only to declare
`Instructions`. A module that offers events imports `pkg/mcp/events`, which
carries no SDK. A host's tests list and subscribe to events through
`pkg/mcp/eventsclient`, which carries no SDK either, and a generation test
builds an event type's schemas through `pkg/mcp/eventsgen`. The pure subpackage
`pkg/mcp/manifest` builds tool manifests and is shared with offline generation,
so the official Go SDK and its dependencies enter the closure of a binary that
assembles this module or imports `pkg/mcp/manifest`.

## Configuration

Input items under the `mcp` namespace, read from the primary config source only:

| Item | Meaning | Default |
|---|---|---|
| `mcp.max-result-bytes` | the largest replay response body a tool call accepts, in bytes; positive | 1 MiB |
| `mcp.max-event-bytes` | the largest payload of one event of a subscription, in bytes; positive | 1 MiB |
| `mcp.servers` | the servers, each a name mapped to an entry | empty |
| `mcp.servers.<name>.endpoint` | the endpoint the server's route is mounted on; required | — |
| `mcp.servers.<name>.path` | the route path, in the form gin keeps it; required, literal | — |

A server name is lowercase letters, digits and `-`, starting with a letter. A
server path is built from RFC 3986 `pchar` and `/`, with no `:` or `*` in a
segment and no percent-encoding: routes match the decoded path, so a `%XX` path
is unreachable as written. An unknown key inside a server entry fails the
startup, and the error names the keys a server takes.

With `mcp.servers` empty or absent the module states `StateDisabled` in `Prepare`
with the reason, rather than failing: a host may name the module in every build
and only write servers in a run that has tools to offer. A malformed entry still
fails with `ErrInvalidConfig`.

## The manifest package

Tool-list construction and offering-time filtering live in the pure subpackage
`pkg/mcp/manifest`, shared by this module and offline generation. It imports
only `pkg/core`, `pkg/http` and the official Go SDK; it reads no registry,
resolves no capability, touches no lifecycle and registers no module when
imported.

`manifest.Build(specs, opts)` takes the `http.Spec` resources to include (the
caller filters enablement), the declared endpoint names, the tenant-resolving
endpoint names, the configured server names and an optional endpoint check. It
returns one `manifest.Server` per configured server, sorted by name, with tools
in runtime order and each tool's definition, replay facts, `SuccessMediaType`
and `Tenanted` flag. It reports an operation naming an unconfigured
server through `Options.OnUnknownServer`, and fails with the same text and
identities as `Init`: `ErrUnsupportedOperation`, `ErrToolConflict` and the
endpoint error. This module sets `Options.CheckEndpoint` to call
`Router.Endpoint`, so a supplied `Router` keeps its own acceptance and error
text while a built-in `Router`'s wording still wraps `http.ErrUnknownEndpoint`;
with a nil `CheckEndpoint`, `Build` checks `Options.DeclaredEndpoints` instead.

`manifest.FilterForOffering(servers, offering)` returns the servers with the
tools the assembly can offer and the withheld tools grouped by reason, without
modifying its input. A non-empty `Offering.TenantedReason` withholds every
tenant-addressed tool; otherwise `Offering.PathReason` decides each
tenant-addressed tool. `Start` logs the withheld groups with the same warning
as before.

## What a module declares

A module that wants its tools used together on one server declares an
`Instructions` resource:

```go
mcp.Instructions{Server: "agent", Text: "…"}
```

The text reaches the client in the `initialize` answer, so it says how that
server's tools fit together. The module must be in this run's participating set;
a declaration from a module that is disabled, or reached only through
`AllResources`, contributes nothing. Several modules' texts for one server are
joined in ascending module-name order with a blank line between them. A
declaration that names a server the configuration does not define is logged at
info and skipped; a `Server` that is not a server name, or an empty `Text`, fails
the startup with `ErrInvalidInstructions`.

## Tools

At `Init` the module builds each configured server's tools through
`manifest.Build` from the `x-speed-mcp` extensions of the enabled set's
`http.Spec` fragments. The fragment's operation supplies the name (its
`operationId`), the title (its `summary`), the descriptions, the parameters and
the request and success schemas; the extension supplies the servers and the
resolved hints. A `tenants`-scope operation drops the `tenant` parameter,
because the tenant comes from the request identity's bound tenant. An operation
whose target endpoint is guarded by `tenant.EndpointTenancy` is tenant-addressed
too, even outside the `tenants` scope. At `Start`, the module passes the
assembly's tenant capability to `manifest.FilterForOffering`; the
tenant-addressed tools whose replay path the selected addresser cannot carry
the tenant name in without rewriting another segment are dropped and named in a
warning: with the `path` extraction, a tool whose path template names no tenant
segment is not offered, because the extraction would replace the configured
`path-index` segment. A module that is disabled, or reached only through
`AllResources`, contributes no tool: this process mounts no route for it.

Every 2xx response of an exported operation is JSON or bodiless. An operation
that answers `text/event-stream` cannot be a tool: the error says so and names
`pkg/mcp/events`, the interface a module offers events to agents through. Media
types compare by their lower-case base type, so parameters and case do not
matter.

The extension is decoded strictly. A missing hint, an unknown member, a
`null` extension, a member of the wrong type, or an empty or malformed server
list makes the operation unsupported rather than a tool with zero-valued
hints. An operation that cannot be a tool fails `Init` with
`ErrUnsupportedOperation`. Two tools of one name on one server fail `Init`
with `ErrToolConflict`. A Spec naming an endpoint the Router does not accept
fails `Init` with the error `Router.Endpoint` returns, which wraps
`http.ErrUnknownEndpoint` for the built-in `Router`.

`tools/list` reports the built tools and is the same for every caller. A
`tools/call` checks the arguments by the declared properties and scalar/path
rules (undeclared names, missing or non-scalar path arguments, path values that
cannot fill one segment, a trailing catch-all value that is empty or has an
empty, `.` or `..` segment, and non-scalar or undeclared-array query values), not
by full JSON Schema type validation; `body` validation belongs to the
operation's HTTP binding. It takes the bound tenant for a tenant-addressed tool,
builds an HTTP request from the operation's path template, query parameters and
`body` argument, copies the MCP
request's headers and connection attributes, and hands it to the target endpoint
through `http.Dispatcher`. The one path parameter a fragment marks
`x-speed-path-remainder` (an operation path ending in gin's `*name`) may hold
`/`: its value is split on `/` and each segment escaped on its own, so the
replay reaches the endpoint and route a direct request with the same path
reaches. The template is filled one whole `{name}` segment at a time, and a
value is never searched for further placeholders; every other path argument
still fills one segment, in a tool with a remainder argument or without. A
tenant name always fills one segment. When a roster is assembled, a tenant-addressed call
whose bound tenant it reports as deleted, or whose bound tenant has no row, is
refused without a replay, and the error result tells the client to authorize
again and choose a tenant. A roster that cannot be read answers as a refused
dispatch does, with the 503 problem document. The target endpoint's chain
decides access, resolves the tenant and audits the call, exactly as it does for
a request that arrived over the socket. The answer becomes the tool result: a
2xx body is the text, with `structuredContent` when the tool has an output
schema; a non-2xx body is an error result, as are a body past
`mcp.max-result-bytes`, a refused dispatch, and a call that cannot be built. No
tool-call failure changes the MCP request's status.

Argument, tenant and result-size refusals made before or around replay are
plain-text error results; only dispatch refusals and tenant-name or
roster read failures carry the 503 problem document, while a non-2xx replay
carries the target response body.

## Events

A module offers events with an `events.Type` in its `Resources` and a source it
registers in `Init`; `pkg/mcp/events/AGENTS.md` says how. This module serves them
through the MCP events extension, pinned in `docs/references.md`
(`REF-mcp-events`), to clients on protocol 2026-07-28 or later. An older client
is told of no extension, and its methods are unknown to it.

- **Judged at start-up.** Names, schemas and guards are judged in `Init`, and
  every declared type must have its source by `Start`. A fault fails with
  `ErrInvalidEventType`, naming the module and the type. A server name the
  configuration does not define is logged at info and skipped. A type whose guard
  is tenant-addressed is withheld where a tenant-addressed tool is.
- **The guard decides, not this module.** `Type.Guard` is replayed through its
  endpoint's whole chain with the subscriber's credentials, as a tool call is,
  once before the subscription opens, every 5 minutes while it lasts, and at
  once when a stream that implements `events.Rechecker` closes its recheck
  channel. A request that arrives while a run is in flight gets one more run
  after it, and the requests until that run starts share it. 403, 404
  and 410 mean no access, 400 and 422 mean invalid arguments, and any other
  failure but a 401 decides nothing: it refuses an opening and leaves an open
  subscription alone. A 401 refuses an opening as no access; later it means the
  stream's credentials have expired or were revoked, and the stream ends with its
  final result and no `terminated`, so the client comes back with fresh ones.
- **Only an application-given reason reaches the client.** When a guard answer
  refuses or ends a subscription and is `application/problem+json`, the error's
  `data.reason` is the problem's `type`; when a source ends with an error that
  wraps `events.Ended(reason)`, the `-32023`, before or after opening, carries
  that reason. No other member of the problem document and no error text is sent
  or kept. An empty reason or `about:blank` sends no `data`; a reason past 256
  bytes, not UTF-8 or holding a control character, and a problem document past
  64 KiB, one that is not valid UTF-8 or not a JSON object, or whose `type` is
  not a string, send none either and log a Warn without the value.
- **A guard replay is marked.** In the chain and handler a guard replay passes
  through, `GuardCheckOf(ctx)` returns the event's name and true; in a tool
  call's replay and in every other request it returns "" and false. A layer or
  handler may use it only to leave the run out of its own accounting and
  metering, never to answer differently: the guard would then no longer judge
  what a call with the same credentials gets.
- **`events/stream` never reaches the SDK.** The SDK cannot send the extension's
  notifications. The header, version and metadata checks the SDK makes for other
  requests are made here for this one; a change to either side needs a look at
  the other. `events/list` and the extension's declaration go through the SDK.
- **The wire constants are defined once, in `pkg/mcp/eventsclient`.** The
  protocol version, extension id, method names, header names, `_meta` keys and
  error codes this module answers with come from there, and a test pins the
  ones the SDK also defines to the SDK's values. A change to the wire form
  changes the client in the same commit; the conformance test drives this
  module's server through the client.
- **The client holds the position.** This module stores no event and no
  subscription. It hands out no position after events it has not yet sent.
- **Nothing a source or a client does may hold a subscription's other parts.**
  Source calls and guard runs have a goroutine and a time limit each, every
  message has a write deadline of its own, and a drain ends a subscription within
  5 seconds. The listener's `write-timeout` does not cut a subscription.
- **Logs carry no arguments, cursor, payload or credential.**

## Sentinels

`ErrInvalidConfig` is `errors.New("mcp: invalid configuration value")`,
`ErrInvalidInstructions` is `errors.New("mcp: instructions are not usable")`,
`ErrInvalidEventType` is `errors.New("mcp: an event type is not usable")`,
`ErrUnsupportedOperation` is `errors.New("mcp: an exported operation cannot be
a tool")` and `ErrToolConflict` is `errors.New("mcp: two tools on one server
share a name")`. They are matched with `errors.Is`, and their texts name the
configuration key or the module and the fault; a configuration fault names the
full key path and the value. `ErrUnsupportedOperation` and `ErrToolConflict`
are declared in `pkg/mcp/manifest` and re-exported here as aliases to the same
error values, so `errors.Is` matches them across both packages.

## The endpoint

Each server mounts `POST <path>` on its endpoint through `Endpoint.Route`. The
route answers stateless JSON-RPC: no `Mcp-Session-Id` is sent, each request gets
a server of its own, and `GET` and `DELETE` get the endpoint's 405 with
`Allow: POST`. A JSON array of messages is refused with a 400 problem document
before the SDK sees it.

The route needs the entry point's `Router` and `Dispatcher`. When an `authz.Gate`
is assembled the route is registered open, because an MCP request performs no
operation of its own; when another module already declares that method and path,
`Init` fails with `ErrInvalidConfig` and leaves that declaration in place. An
endpoint the configuration does not declare fails `Init` with an error wrapping
`http.ErrUnknownEndpoint`; a path outside the endpoint's claimed prefixes fails
`Serve` with `http.ErrUnclaimedRoute`.

## Dependencies

The official Go SDK is pinned at `github.com/modelcontextprotocol/go-sdk`
v1.9.1, required by `pkg/go.mod`. Tool construction and offering filtering
live in `pkg/mcp/manifest`, which shares that dependency; `deps_test.go`
checks that `pkg/mcp` and `pkg/mcp/manifest` stay inside the design import
set and that no module below `pkg/mcp` reaches either package, so the SDK
stays out of those closures. `github.com/google/jsonschema-go`, already in the
SDK's closure, checks the schemas of event types and the arguments of a
subscription. `pkg/clock` is in the design import set for the optional clock
the subscription timing follows: the heartbeat, the guard interval, the read
retry back-off, and the opening and per-call limits. Write deadlines on the
stream stay on the real clock.

`pkg/mcp/eventsclient` imports the standard library alone, which its own
`deps_test.go` holds; this module imports it for the wire constants.
`pkg/mcp/eventsgen` forwards to `pkg/internal/openapigen` and so reaches the
generator's build-time libraries. No non-test code imports it: `deps_test.go`
names it and checks that it stays out of this module's closure.

## Running the tests

`go -C pkg test ./mcp/...` from the repository root. The cases build a private
registry per test, and one that starts a listener binds port 0. The `./mcp/...`
pattern includes `pkg/mcp/manifest`, `pkg/mcp/eventsclient` and
`pkg/mcp/eventsgen`; `env -C pkg golangci-lint run ./mcp/...` lints them all.
