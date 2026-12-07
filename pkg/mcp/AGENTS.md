# pkg/mcp

The MCP module: it mounts a named MCP server on an endpoint at a path and
answers the MCP protocol over it. It delivers no capability. It registers the
module named `mcp`.

A host names it in a command; a module imports it only to declare `Instructions`,
so the official Go SDK and its dependencies enter only the closure of a binary
that assembles this module.

## Running the tests

`go -C pkg test ./mcp/...` from the repository root. The cases build a private
registry per test, and one that starts a listener binds port 0.
