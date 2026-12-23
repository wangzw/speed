# pkg/mcp/eventsgen

The importable entry point to the event schema generator, for a module the Go
internal rule does not admit to `pkg/internal/openapigen`, such as a host
module under `starters/` or outside this repository.

It holds one function and no logic:

```go
func Schema(v any) (json.RawMessage, error)
```

`Schema` forwards to `pkg/internal/openapigen.EventSchema`, so a host's
generation test runs exactly the code a module inside `pkg` runs. What the
schema looks like is in `pkg/internal/openapigen/AGENTS.md`, "Event schemas".

## Using it

A host's generation test calls `Schema` with the arguments type and the payload
type of each event it offers, writes each result to a committed JSON file when
its update variable is set, and otherwise fails when the file differs. The
module embeds the files with `go:embed` into `[]byte` variables and puts them
in `events.Type.Arguments` and `events.Type.Payload`. Nothing checks a payload
against its schema when it is sent.

## Dependency face

This package reaches the generator's build-time libraries
(`swaggest/openapi-go`, `swaggest/jsonschema-go`) and nothing else. Nothing
imports it from non-test code, so no host binary links it or those libraries;
`pkg/mcp/deps_test.go` names it and checks that `pkg/mcp` does not reach it.

## Running it

```
go -C pkg build ./mcp/eventsgen/...
go -C pkg test ./mcp/...
env -C pkg golangci-lint run ./mcp/eventsgen/...
```
