# pkg/mcp

The MCP module: it mounts a named MCP server on an endpoint at a path and
answers the MCP protocol over it. It delivers no capability. It registers the
module named `mcp`.

A host names it in a command; a module imports it only to declare `Instructions`,
so the official Go SDK and its dependencies enter only the closure of a binary
that assembles this module.

## Configuration

Input items under the `mcp` namespace, read from the primary config source only:

| Item | Meaning | Default |
|---|---|---|
| `mcp.max-result-bytes` | the largest replay response body a tool call accepts, in bytes; positive | 1 MiB |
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

## Sentinels

`ErrInvalidConfig` is `errors.New("mcp: invalid configuration value")` and
`ErrInvalidInstructions` is `errors.New("mcp: instructions are not usable")`.
They are matched with `errors.Is`, and their texts name the configuration key
or the module and the fault; a configuration fault names the full key path and
the value.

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
v1.9.0, required by `pkg/go.mod`.

## Running the tests

`go -C pkg test ./mcp/...` from the repository root. The cases build a private
registry per test, and one that starts a listener binds port 0.
