# pkg/internal/openapigen

The generator that turns a module's operation declarations into its OpenAPI
fragment. It registers no module, delivers no capability and touches no
lifecycle: it is a build-time library called by a module's generation test, and
it never enters a running process.

## API

```go
func Generate(title, version string, operations http.Operations) ([]byte, error)
func EventSchema(v any) (json.RawMessage, error)
```

`Generate` reads `pkg/http`'s declaration types — `Operation`, `Body`,
`Response` — and returns the module's fragment as JSON. `title` and `version`
become the fragment's `info` section. Paths stay relative to the API root, the
form every fragment in this repository uses.

The declarations describe:

- an operation's id, method, path, summary and description;
- its parameters as an `Input` struct whose fields carry `path:"name"`,
  `query:"name"`, `header:"name"` or `cookie:"name"` tags, with the field type
  and its tags giving the schema and its description;
- its request body as a media type and a structure type;
- its responses as status, description, an optional headers struct (fields
  tagged `header:"Name"`) and an optional body.

Descriptions and schema constraints are struct tags read by
`github.com/swaggest/jsonschema-go`: `description`, `required`, `format`,
`pattern`, `minimum`, `maximum`, `enum` and the rest, plus `nullable:"false"`
to keep a slice out of a null union. A pointer field a client may receive as
`null` carries `nullable:"true"`; it is the only way a field is published
nullable. A marked pointer to a named structure is published as
`anyOf: [null, $ref]`, because the library writes the structure as a `$ref` and
a null type cannot sit beside it. Marking a non-pointer type or a field whose
json tag carries `omitempty` or `omitzero` (which leaves the key out rather than
writing `null`) stops the build; the form tag's options do not count, because
an answer is JSON encoded and `encoding/json` reads the json tag alone.

A pointer in a response structure that carries neither `nullable:"true"` nor a
json tag option that omits it also stops the build and names the field, because
a nil pointer there is written as `null`; a request pointer is exempt, since a
nil one there means the caller left the member out. The walk follows the fields
a response reaches through pointers, slices, arrays, maps and embedded structs,
including an embedded struct of unexported type, whose exported fields
`encoding/json` expands. A pointer reached through a slice, array or map
element stops the build outright: a nil element is written as `null` and no
per-item tag can mark it. A nil slice or map without `omitempty` or `omitzero`
is written as `null` too, but that is the handler's responsibility to avoid;
the check does not cover it. A struct-level description goes on a blank field:

```go
_ struct{} `description:"..."`
```

## The request and reply forms

The generator mirrors the entry point's binding and reply model:

- **Request bodies** follow the declared `RequestBody`: JSON bodies carry the
  `json`-tagged fields, form bodies the `form`-tagged ones, multipart bodies the
  form fields plus file fields published as binary strings, and an
  octet-stream body is a binary string. The request body's description and
  required flag are published, and a body structure's own description goes on
  a blank field of the input, the same convention an answer structure uses.
- **Responses** follow the reply kind the declaration allows: a JSON body is
  the declared structure's schema; an octet-stream or other non-text payload is
  a binary string; a text payload is a string; `text/event-stream` publishes
  the media type with no body schema; a redirect publishes its `Location`; a
  204/304 publishes no content. A declared media type of `*/*` publishes a
  `*/*` content entry with a binary schema.
- **Declarations the entry point refuses are refused here too**: a body on a
  no-body status, a body-tagged input without a media type, an unknown media
  type, a JSON answer without a structure, and a simple operation without
  exactly one 2xx.

## The dependency

The generator bridges `github.com/swaggest/openapi-go` and
`github.com/swaggest/jsonschema-go`: the library reflects Go types into JSON
Schemas and assembles an OpenAPI 3.1 document, and this package maps the
declarations onto it and normalises the output.

Both are **build-time dependencies**. Nothing in a module's non-test code
imports this package, so no host binary links them, and `pkg/http`'s dependency
budget is unchanged. `pkg/go.mod` carries them because this package lives in
that module.

A module outside `pkg` — a host under `starters/` — reaches `Generate` through
`pkg/http/openapigen`, which forwards here. The implementation stays in this
package because the internal path keeps it out of reach of non-test host code;
the forwarding package exists only because the internal rule does not admit an
importer outside the `pkg` tree.

## Normalisation

The library's defaults are not the platform's shape, so `Generate` normalises:

- `ProblemDocument` is published under the component name `Problem`, and every
  `$ref` with it, because the component is shared verbatim by every fragment.
  It is published open (`additionalProperties: true`, from the tag on the
  document's `_` field), because a problem document may carry RFC 9457
  extension members beside its five reserved ones; its `Extensions` field is
  tagged `json:"-"` and is not a property;
- `null` is dropped from type unions, except for a pointer field marked
  `nullable:"true"`, which keeps it. A marked pointer to a named structure
  joins the null through an `anyOf` that holds the null type and the `$ref`,
  since the reference cannot share a type union with it. The marker that
  records a scalar declaration is removed before the fragment is written. The
  no-null rule is the platform's published shape, not a limit of the library or
  of any consumer; the explicit tag is the only way a field joins a null union,
  so every nullable field a fragment publishes was declared that way;
- a parameter's schema does not repeat the parameter's description;
- response headers carry no `style`;
- an exported operation carries the `x-speed-mcp` extension (`ToolExtensionKey`)
  with its hints resolved against its method, from `Tool.Extension`; an
  operation with no export option carries no such key, and every other byte of
  its fragment is unchanged;
- a path whose last segment is gin's catch-all `*name` is published with that
  segment as `{name}`, and the `name` path parameter carries
  `x-speed-path-remainder: true` (`PathRemainderExtensionKey`), the mark that
  its value may contain `/`; a catch-all without a `path`-tagged input field of
  its name stops the build. A path without a catch-all is unchanged, so every
  existing fragment keeps its bytes;
- components are named by their Go type without the declaring package's prefix.

Changing a normalisation rule changes the contract bytes for every generated
fragment; do it together with the fragments it affects.

## Event schemas

`EventSchema` turns a Go structure into the JSON Schema an `events.Type` carries
as `Arguments` or `Payload`. It reads the same struct tags, applies the same
nullability rules and names components the same way as `Generate`, the response
rules included, because an event payload is what a client receives. The root is
the structure itself with `type: object`; named nested structures go into
`$defs` and are referenced as `#/$defs/<Name>`; nothing outside the schema is
referenced, and no `$schema` or `$id` is written. That is what
`docs/design/modules/design-mcp.md` requires of an event type's schemas. A value
that is not a structure or a pointer to one, and two distinct types that would
share a `$defs` name, fail. The output is two-space indented JSON ending in a
newline, the same bytes for the same type.

A refactor that shares the reflector set-up between `Generate` and
`EventSchema` changes no fragment byte: every fragment drift test still passes.
Hosts outside `pkg` reach `EventSchema` through `pkg/mcp/eventsgen`.

## Generating and checking

A migrated module carries a test that generates its fragment and compares it
with the committed file, writing it when `UPDATE_FRAGMENTS=1`:

```
UPDATE_FRAGMENTS=1 go -C pkg test ./feature/board -run TestTheFragmentIsGeneratedFromTheDeclarations
```

Without the variable the same test is the drift gate: a declaration that changed
without regenerating the fragment fails it. `make check` runs it.

## Running it

```
go -C pkg build ./internal/openapigen/...
go -C pkg test ./internal/openapigen/...
env -C pkg golangci-lint run ./internal/openapigen/...
```
