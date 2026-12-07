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

## Sentinels

`ErrInvalidConfig` is `errors.New("mcp: invalid configuration value")`. It is
matched with `errors.Is`; its text names the full configuration key path and
the value.

## Running the tests

`go -C pkg test ./mcp/...` from the repository root. The cases build a private
registry per test, and one that starts a listener binds port 0.
