# pkg/mcp/manifest

The pure MCP tool manifest builder shared by `pkg/mcp` and offline generation.
It builds per-server tool definitions from `http.Spec` fragments and filters
them by what an assembly can offer. It registers no module, has no lifecycle,
delivers no capability and declares no resource.

## Exported API

```go
type Tool struct {
    Definition       *mcpsdk.Tool
    Module           string
    Endpoint         string
    Method           string
    Path             string
    PathParams       []string
    PathRemainder    string
    Query            []string
    Body             bool
    SuccessMediaType string
    Tenanted         bool
}

type Server struct {
    Name  string
    Tools []Tool
}

type Options struct {
    DeclaredEndpoints        []string
    TenantResolvingEndpoints []string
    Servers                  []string
    CheckEndpoint            func(endpoint string) error
    OnUnknownServer          func(module, operation, server string)
}

type Offering struct {
    TenantedReason string
    PathReason     func(method, path string, pathParams []string) string
}

type Dropped struct {
    Reason string
    Tools  []string
}

func Build(specs []core.Resource[speedhttp.Spec], opts Options) ([]Server, error)
func BuildOperation(specs []core.Resource[speedhttp.Spec], operationID string, opts Options) (Tool, error)
func FilterForOffering(servers []Server, offering Offering) (kept []Server, dropped []Dropped)

var (
    ErrUnsupportedOperation = errors.New("mcp: an exported operation cannot be a tool")
    ErrToolConflict         = errors.New("mcp: two tools on one server share a name")
    ErrUnknownOperation     = errors.New("mcp: no operation has this identifier")
)
```

## Purity

The package reads no registry, resolves no capability, touches no lifecycle
and registers no module when imported. It imports only the standard library,
`pkg/core`, `pkg/http` and the official Go SDK; it performs no I/O and mutates
no package-level state. `Build` consumes the `http.Spec` resources it is
handed, so the caller filters specs to its enabled or participating set.

## Build

`Build` reads specs in slice order, operations of each fragment in path-name
ascending order and method order `get`, `put`, `post`, `delete`, `options`,
`head`, `patch`, `trace`, and extension servers in extension list order. It
returns one `Server` per distinct name in
`Options.Servers`, sorted by name, with tools in encounter order. An extension
server not listed in `Options.Servers` is reported through
`Options.OnUnknownServer` and skipped.

`Tool.Definition` is always a freshly built, non-nil `*mcpsdk.Tool`. `Module`,
`Endpoint`, `Method`, `Path`, `PathParams`, `Query` and `Body` carry the replay
facts; `Path` is `Spec.ResolvePath` of the template, `Method` is upper-case,
`PathParams` follow template order and `Query` follows fragment declaration
order. `PathRemainder` names the path parameter whose value may hold `/`: the
one the fragment marks `x-speed-path-remainder: true`, which is the template's
last segment; it is empty when no parameter is marked. A marker on a parameter
that is not a path parameter or not the template's last segment, a marker value
other than `true`, more than one marker, or a marker on the `tenant` parameter
of a tenant-addressed operation makes the operation unsupported. `SuccessMediaType` is `application/json` when at least one 2xx response
declares a body, and empty when every 2xx response is bodiless. `Tenanted` is
true for tenants-scope operations and for endpoints in
`Options.TenantResolvingEndpoints`. An operation that answers
`text/event-stream` cannot be a tool.

An operation that cannot be a tool fails with `ErrUnsupportedOperation`; two
tools of one name on one server fail with `ErrToolConflict`. A Spec endpoint is
checked by `Options.CheckEndpoint` when it is non-nil: a non-nil error is
wrapped in the same outer text Build uses for an undeclared endpoint. When
`Options.CheckEndpoint` is nil, the check is membership in
`Options.DeclaredEndpoints` and the error wraps `http.ErrUnknownEndpoint`. The
texts and first-error ordering match the runtime module's `Init`.

## BuildOperation

`BuildOperation` finds one operation by its `operationId`, with or without an
`x-speed-mcp` extension, and returns the `Tool` `Build` would give for it, after
the same checks. It serves a caller that replays an operation without offering
it as a tool: the guard of an MCP event. An identifier no fragment has fails
with `ErrUnknownOperation`; one that occurs more than once fails with
`ErrUnsupportedOperation`. `Options.Servers` and `Options.OnUnknownServer` have
no effect on it.

## FilterForOffering

`FilterForOffering` returns new slices and never modifies its input. It keeps
server order and kept tool order, including a server whose tools all drop as an
entry with zero tools. A non-empty `Offering.TenantedReason` withholds every
tenant-addressed tool in one group and leaves `PathReason` unused; otherwise
`PathReason` decides each tenant-addressed tool, with an empty answer keeping
it and a non-empty answer withholding it under that reason. A nil `PathReason`
keeps every tenant-addressed tool, and ordinary tools are never passed to it.
`Dropped` groups are ordered by reason ascending with tool names sorted
ascending inside each group; no drops yields no groups. A tool name dropped on
two servers appears twice.

## Dependencies

The package's direct repo imports are only `pkg/core` and `pkg/http`, plus the
official Go SDK; it imports no `pkg/config`, `pkg/tenant`, `pkg/authn`,
`pkg/authz` or `pkg/log`. `pkg/mcp/deps_test.go` checks this package's direct
import set, checks `pkg/mcp`'s design import set, and verifies that no module
below `pkg/mcp` reaches either `pkg/mcp` or `pkg/mcp/manifest`, keeping the SDK
out of those closures.

## Running the tests

```text
go -C pkg test ./mcp/...
env -C pkg golangci-lint run ./mcp/manifest/...
```
