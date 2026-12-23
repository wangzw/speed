# pkg/http

The HTTP entry point module, a wrapper of gin: the registration surface modules
bind routes and middleware through, the `Spec` and `Operations` resource types
they declare their API as, and the error response every layer and handler writes
through (`Problem`, `ProblemDocument`, `Fail`, the optional
`ErrorResponder`), and the optional `FailureGrader` that grades the record a
handler's returned failure leaves. A middleware layer
declares the stage it belongs to, which is where the chain's cross-category
order comes from, and the capability tokens it stands for, which is what another
layer's constraints point at. The root package registers the module, named
`http`, when it is initialised.

The configuration declares two sets: **listeners**, one socket each, and
**endpoints**, one middleware chain and route table each, hung on a listener by
name. A registrant takes an endpoint up by name and binds its routes and layers
there; several endpoints may share one listener's socket. Two module-level items,
`http.trusted-proxies` and `http.remote-ip-headers`, name the networks in front
of the deployment and the headers a trusted proxy writes the client address
into; an endpoint that omits either inherits the module-level list, and one that
writes it — an explicit `[]` included — overrides it. Both are empty by default,
which trusts no proxy and leaves gin's own header order. Each endpoint claims
the path prefixes it answers under `http.endpoints.<name>.prefixes`; omitting
the key claims `/`, which makes the endpoint its listener's fallback — the one
that answers the paths no other endpoint claims. A listener's dispatch selects
an endpoint by those claims alone, the longest matching one winning, and hands
the request to that endpoint's engine: a request under a claim is answered by
that endpoint even when no route registered the path, so a mistyped API path
gets that endpoint's own 404 rather than the fallback's 200. Registered routes
take no part in selection; at startup each route's literal leading path must
select the endpoint that registered it, or the startup fails with
`ErrUnclaimedRoute`. Two endpoints claiming one prefix on a listener, `/`
included, fail the startup as `ErrClaimConflict`.

**A listener or endpoint entry that leaves a member out takes the
module-level default.** The listener and endpoint sets are container leaves
and are replaced whole, so an entry is never merged with the prototype member
by member; a member the entry omits comes from six scalar items instead:
`http.listener-defaults.{read-header-timeout,read-timeout,write-timeout,idle-timeout,drain-timeout}`
and `http.endpoint-defaults.max-body-bytes`. They accept the primary source and
the environment, a host may rewrite them in its defaults document, and their
prototype values are this module's own defaults (10 s, 30 s, 30 s, 120 s,
30 s and 1 MiB). A member the entry writes wins. A default follows the rules
of the member it stands for: a negative value is refused, `read-header-timeout`
and `drain-timeout` refuse 0, the other durations read 0 as off and
`max-body-bytes` reads 0 as no limit; a violation fails `Prepare` with
`ErrInvalidConfig` naming the full key. The two decoding members below have no
default.

**An endpoint may accept compressed request bodies.**
`http.endpoints.<name>.request-encodings` lists the content codings it
decodes, `gzip` and `deflate` only; omitting it or writing `[]` installs
nothing, and an encoded body reaches the handler unchanged. An endpoint that
lists a coding must give `max-decoded-body-bytes`, a positive bound on the
decoded bytes, and one that lists none must not give it; an endpoint that
lists a coding must also have a non-zero effective `max-body-bytes`, the
`endpoint-defaults` value included. The built-in layer
`http:body-decode` then runs right after `http:body-limit` and before every
identify-stage layer, and the chain line lists it only on such an endpoint. A
body in a listed coding (`x-gzip` counts as `gzip`) is replaced by a streaming
decoder and loses its `Content-Encoding` and `Content-Length` headers; an
unlisted or stacked coding is a 415 carrying `Accept-Encoding`; a coding
header that cannot be read is a 400. The decoded bytes are bounded like the
second step of the body limit: the first read past the bound records the
`*net/http.MaxBytesError` in `c.Errors` and logs once, and on a request that
matched a route the body-limit layer answers 413, as it does for a read past
`max-body-bytes`, whatever the handler does with the failed read.
ADR-http-request-decoding records the placement.

**An HTTP/2 listener's write-byte timeout is its `write-timeout`.** The module
sets `net/http.HTTP2Config.WriteByteTimeout` to the listener's `write-timeout`:
with a positive value, a connection on which no byte can be written for that
long is closed, so a write blocked on a peer that stopped reading returns an
error, the handler returns and every stream on the connection ends (closing a
TLS connection sends `close_notify` under a fixed 5 s write deadline, so the
handler may return up to 5 s after the write-byte timeout); a
`write-timeout` of 0 leaves the write-byte timeout unset, and a stalled write
then ends only when the connection is closed elsewhere. `SetWriteDeadline`
through `net/http.ResponseController` on HTTP/2 sets a stream deadline whose
expiry queues a reset of that stream; it does not interrupt a write already
blocked on the socket, and a zero deadline does not clear the write-byte
timeout. A drain sets no new deadline: a handler blocked in such a write ends
when the write-byte timeout and its close wait (up to 5 s on TLS) finish before
`drain-timeout`, or else when the drain cuts the connection and reports
`ErrDrainTimeout`.

**Work that should stop when the drain begins takes a drain context.** A drain
never cancels a request's own context. `DrainContext(ctx)` returns a context
derived from ctx that is also cancelled, with `ErrDraining` as its cause, once
the endpoint serving the request begins to drain; it is cancelled already when
the drain began before the call, and a ctx that carries no draining signal
leaves it to ctx and the returned `CancelFunc`. When ctx itself ends, the cause
is ctx's own, so `context.Cause` tells a drain from a client that went away.
No goroutine outlives the end of ctx or the `CancelFunc` call, and the caller
still calls the `CancelFunc`. `ErrDraining` implements `Failure` with status
503: a handler that returns `context.Cause` of that context, or an error
wrapping it, is answered 503 when the operation declares 503, and 500 otherwise.

**A drain that runs out its `drain-timeout` leaves a record.** Besides returning
an error wrapping `ErrDrainTimeout`, the listener writes one Warn on the
module's logger, `an HTTP listener's drain timed out and its remaining
connections were cut`, with `listener`, `drain-timeout` and `setting` (the
key path `http.listeners.<name>.drain-timeout`), once per listener. Core joins
the `Stop` failures with `errors.Join`, so `errors.Is(err, ErrDrainTimeout)`
holds on the error `Run` and `Drive` return; whether a stop that failed only
that way counts as a clean exit is the host's choice.

**A module may hand the entry point an in-process request.** `Dispatcher`
(taken up with `core.Resolve[http.Dispatcher](reg)`) takes the request, the
context of the request the caller is serving, and the endpoint whose listener
should answer it, then runs the request through the same chain a socket
request takes: the endpoint name only finds the listener, and the path's claim
selects the endpoint that answers. The request carries the context the socket
path builds — the injected logger, the `ErrorResponder`, the `FailureGrader`
and that listener's `Draining` signal — and counts as in flight for the drain.
An undeclared endpoint returns `ErrUnknownEndpoint`; a listener that is not
accepting returns
`ErrNotAccepting`; neither writes the response, so the caller decides how to
answer its own request. The module delivers the capability exclusively, from
the same instance as `Router`, so a host that supplies its own instance for
this module must implement both.

**A listener's bound address can be read in process through the optional
`ListenerAddresses` interface.** The `Router` instance this module delivers
also implements it. Its `ListenAddr(name string) (string, error)` returns the
address the named listener actually bound: the value of the `address`
attribute of the `an HTTP listener is listening` record,
`net.Listener.Addr().String()`, with the OS-assigned port for `:0` and the
inherited socket's local address for `fd:<n>`. The
`Router` interface is not extended, so a host-supplied instance keeps working
without implementing it, and callers assert the optional interface on the
`Router` value. An undeclared listener name returns an error wrapping
`ErrUnknownListener`; a declared listener that has not bound an address yet
returns an error wrapping `ErrNotAccepting`; once bound, the last bound
address is returned, including after `Stop`. The call is safe from any
goroutine and does not block on in-flight requests.

**A listener can inherit a listening socket the host opened.** An address
written `fd:<n>`, with `<n>` an unsigned decimal descriptor number, makes the
listener take up the already-open descriptor `<n>` at `Serve` in place of
binding; every address that starts with `fd:` is read this way. The module
works on its own duplicate and never closes `<n>`, not on `Stop`, not on
`Close` and not on a startup rollback: `Stop` ends the module's accept loop
while the socket stays listening until the host closes it, and a later
assembly in the same process can serve on the same `fd:<n>`. Inheritance is
offered on Unix only. An `fd:` address on another platform, a malformed one,
and two listeners naming the same descriptor fail `Prepare` with
`ErrInvalidConfig`; a descriptor that is not open, not a socket, not a TCP
stream socket or not listening fails `Serve` with `ErrListen`. TLS, the
timeouts and the drain work as for a bound listener; the listening record's
`address` attribute and `ListenAddr` report the socket's local address, and
`configured` reports `fd:<n>`. The module reads no `LISTEN_FDS`-style
environment: the host's configuration says which descriptor serves which
listener (`docs/adr/adr-http-inherited-listener.md`).

**Every request handed to an endpoint carries an entry record.** `EntryOf`
reads it: `Entry.Endpoint` is the endpoint the request entered through, and
`Entry.Derived` says another request derived it through `Dispatch`. Selection
writes the record of a socket request; a dispatched request inherits the entry
endpoint of the request it came from, with `Derived` true, and selection does
not overwrite it. There is no exported writer: the record lives only in the
request context, and no header or other sender-controlled input reaches it. The
access log line adds the attribute `entry_endpoint` for a derived request only,
`operation` when `OperationOf` reports an ID, and `problem_type` when the error
response written through `Fail` carries a non-empty problem type.

**A request routed through a bound operation carries its operation ID.**
When a request enters an endpoint, its request context receives a writable
operation ID slot before the layer chain runs; every entering request and every
request derived by `Dispatch` gets a fresh empty slot and never inherits the
operation ID of the context it came from. `OperationOf` reads the slot: the
handler `Operation.Handle` or `ReplyOperation.Handle` returns writes the
operation's declared ID into it before binding the input, so the ID is present
when binding refuses the request and the handler body never runs. The handler's
context argument carries the slot, and every context derived from the request
context shares it, so a layer outside an inner layer that restores `c.Request`
to its saved context still sees the ID after `c.Next()`. An empty declared ID
counts as written; `ok` reports whether the slot was written, not whether the
ID is non-empty. `ok` is false for a route registered with a plain
`Endpoint.Route`, an unmatched request, a context not derived from a request
handled by this module, and any read before the operation handler runs,
including a layer before `c.Next()` and a wrapper handler that refuses without
calling it; a panic raised before the operation handler runs does not carry
the ID. There is no exported writer: the ID lives only in the request context,
and no header or other sender-controlled input reaches it. A derived request
reports only the ID of the operation route it is dispatched to: absent on a
plain `Endpoint.Route`, its own declared ID on an operation route.

**A request's outcome can be read after the chain returns.** `OutcomeOf(ctx)`
returns an `Outcome`: `Problem` is the problem `Fail` wrote for the request,
`Failed` says `Fail` wrote an error response, and `Panicked` says the recovery
layer handled the request as a defect, set even when the response had already
started and no 500 was written; a declared fault panic answered through `Fail`
sets `Failed` only. A `Fail` that finds the response started records nothing.
The slot is installed beside the operation ID slot, fresh for every entering
request and every request derived by `Dispatch`. `ok` is false only for a
context not derived from a request this module handles; a request that
succeeded reads a zero `Outcome`, and a read before `c.Next()` sees only what
happened so far. Cancellation is not part of the outcome: the reader checks
the request context's `Err`. There is no exported writer, and the slot may be
read from any goroutine.

**A `Spec` carries the path its fragment is relative to.** `Endpoint` names the
logical endpoint; `Prefix`, `Version` and `Scope` are bare segments the reader
joins into the API root (`api` and `v1` compose `/api/v1`; adding `system`
composes `/api/v1/system`), and the fragment's paths are written relative to it
(`/auth/me`). `Scope` is optional and, when set, is `tenants` or `system`: it is
the management level the fragment is published under. An empty scope is the
ordinary surface — the caller's own resources and the unauthenticated sign-in
routes — and its paths hang directly off the root. In the `tenants` scope every
path names the tenant first (`/{tenant}/members`). A fragment outside the API
root, such as the process probes, carries no `Prefix` either. A module serving a
second API version or a second management level declares a second `Spec`.
`Spec.APIRoot` and `Spec.ResolvePath` are the composition; the shape check
refuses a `Prefix` with a leading or trailing slash, a `Version` that is not one
literal segment, a `Scope` that is neither of the two, a `tenants` path that
does not start with `/{tenant}/`, and a path that already carries the composed
root.

**A module may declare its operations instead of writing a fragment.** An
`Operations` resource carries one `Operation[In, Out]` per route: method, path,
summary, description and the response set, with `In` the handler's input and
`Out` its success body. `Operation.Handle` accepts only
`func(context.Context, In) (Out, error)`, and the returned entry-point handler
binds `In` from the request's `path`/`query`/`header`/`cookie` tags and its
`json`-tagged body fields, then writes the declared response. A `query` field
may be a pointer to an integer or a boolean: nil when the parameter is absent
or empty, the parsed value otherwise, `0` and `false` included, published as
its element type and optional. A handler therefore cannot read a parameter the
declaration does not carry, and a body member the declaration does not
describe is refused rather than dropped. A `Failure` returned by the handler
names a status the operation must declare; an undeclared one is answered 500.
`pkg/internal/openapigen` generates the fragment from the same descriptor.
`RouteOperation(e, s, op, handlers...)`
registers the declared route: the descriptor's method and `s.ResolvePath` of
its path, handed to `e.Route` with the handlers, so the route and the
generated fragment cannot disagree on either. It checks nothing else: whether
a declared operation is registered at all stays the module's runtime choice,
and neither `s.Endpoint` against `e` nor the handler against `op` is compared.
A nil `e` or `op`, or a descriptor with an empty method or path, panics at the
call; every other panic is `Route`'s.

**Every instant a published fragment carries is a UTC ISO 8601 string ending in
`Z`.** The contract declares it `type: string, format: date-time`; an absent
instant is `null`, and a field that can be absent is declared nullable. The
format and the split between what the server renders and what the frontend
renders are the decision recorded in ADR-api-time-format.

**An operation declares the level of caller identity its route admits.**
`Operation.Access` (and a reply operation's) is `AccessRequired` at its zero
value, `AccessOptional` or `AccessPublic`, set through the `Public()` and
`Optional()` constructor options. The fragment publishes it as the operation's
`security` requirement, and the authentication capability's mounter registers
the route at the level the declaration names, so the two cannot disagree. A
route that leaves the field out admits only an identified caller.

**An operation may be offered as an MCP tool.** The `ExportTool` constructor
option stores a `Tool` on `Operation.Tool` (and on a reply operation's), and the
descriptor carries it in `OperationDescriptor.Tool`, nil when the operation is
not exported. `Tool` names at least one server and declares the hints a tool
consumer reads; empty `Servers` or a server name outside `^[a-z][a-z0-9-]*$`
panics at construction, like an invalid access level. `Tool.Extension(method)`
resolves the hints for the operation's method: an explicit pointer wins, a nil
one takes the method default, and `OpenWorld` stays nil when unset. `pkg/http`
owns and exports both the `x-speed-mcp` key (`ToolExtensionKey`) and the JSON
shape it carries (`ToolExtension`); `pkg/internal/openapigen` writes the
extension into the operation's fragment.

**An operation's path may end in a catch-all.** The last segment of
`Operation.Path` (and a reply operation's) may be gin's `*name`, as in
`/files/*target`; it takes the rest of the path, slashes included, into that
one parameter. A segment starting with `*` anywhere else, or a `*name` whose
name is empty, starts with a digit or holds a character other than a letter,
digit or underscore, panics in `NewOperation`, `NewReplyOperation`,
`Descriptor` and `Handle`. A catch-all name also may not repeat any `:name`
path parameter of the same path, including a tenant-scoped `:tenant`, and
panics at the same entry points.
Binding drops the leading `/` gin's value carries; a value is split only on
`/`, so a backslash or NUL reaches the handler as written and a handler checks
the value before handing it to an OS path API; an empty value, an empty segment
or a `.` or `..` segment is a 400, like any other path parameter that fails to
bind. The generator writes the segment as `{name}` and marks that
path parameter with the extension `x-speed-path-remainder: true`; `pkg/http`
exports the key as `PathRemainderExtensionKey`, and `pkg/mcp` reads it. A
client built from the fragment percent-encodes `/` as `%2F`; routes still match
the decoded path (no `UseRawPath`), so the decoded slashes land in the
catch-all, and a request that writes the slashes out reaches the same route.
Nothing follows the catch-all, so a value cannot reach another route of the
endpoint; gin refuses a static segment or a parameter at the catch-all's
position. A path without a trailing slash, such as `/files`, does not match a
route ending in a catch-all and answers 404.

**A request body is bound by its declared media type.**
`Operation.Request` (and a reply operation's) is a `*RequestBody`, nil when the
operation takes no body; its media type selects the reader:
`application/json` reads the input's `json`-tagged members,
`application/x-www-form-urlencoded` its `form`-tagged fields,
`multipart/form-data` its `form`- and `file`-tagged fields (a `file` field is
`[]byte`), and `application/octet-stream` its single `raw:"true"` field. A body
whose Content-Type is not the declared one is a 415; a member, form key or part
the declaration does not carry is a 400. A declaration no request could satisfy
— an octet-stream type without exactly one `[]byte` raw field, a raw field under
another media type, a file field that is not `[]byte`, a body tag the declared
media type does not read (a `form` field under JSON, a `json` field under form,
multipart or octet-stream), an unsupported media type — panics when the handler
is built. A body field's `default:"…"` tag is applied on `form` fields only:
binding sets a `form` field (urlencoded or multipart) from the tag, as if the
body had carried that value, when the body does not carry its key, an empty
body the declaration does not require included, so `Validate` sees the
default. A key given an empty value is present: a string field keeps `""` and a
non-string one is still a 400. A JSON body applies no default, since the
decoder creates nested objects and array elements where binding has no place to
apply one; refusing keeps the rule open to applying later without breaking a
declaration. A body default binding cannot honour panics in `NewOperation`,
`NewReplyOperation`, `Descriptor` and `Handle`, naming the operation ID and the
field: a `default` on a `json` field or on a field of any struct type a `json`
field reaches through pointers, slices, arrays, map values or struct fields; a
`form` default that does not parse as the field's type or that the type cannot
hold (`default:"300"` on an `int8`, `default:""` on an integer); a default on a
`required:"true"` or slice `form` field; and a default on a `file` field.
After binding, an input with a `Validate() error` method that refuses
its value is answered 422, with the validator's text as the problem detail. The
`path`, `query`, `header` and `cookie` parameter tags are read for every media
type. An empty query value leaves a non-string parameter unset (`?limit=` is
zero, not a parse failure), while a string keeps the empty value. A value an
integer parameter's or form field's type cannot hold, such as `300` for an
`int8`, is refused like one that does not parse. A `query`, `header` or
`cookie` parameter tagged `required:"true"` that the request leaves out is
refused the same way, a 400 carrying the problem type of the operation's
declared 400, and the handler does not run. Left out means what it means for
every parameter: a query parameter that is missing or, for a non-string field,
empty; a header that is missing or empty; a cookie that is missing. A string
query field given `?q=` and a string cookie sent empty are present and bind the
empty string; a non-string cookie sent empty does not parse and is refused the
same way. A `path` parameter is always present by routing. A tool call that
omits a required query argument replays without it, so binding refuses it
there too. `RequestBody.Description` and
`RequestBody.Required` are published by `pkg/internal/openapigen` with the
request body.

**A parameter's `default` tag is applied when the request leaves the
parameter out.** A `query`, `header` or `cookie` field may carry
`default:"…"`; the generator publishes it as the parameter schema's
`default`, and binding sets the field from it, as if the request had sent
that value, when the parameter is absent: a query parameter that is missing
or, for a non-string field, empty; a header that is missing or empty; a
cookie that is missing. A string query field given `?q=` keeps the empty
string. A pointer query field points to the default instead of staying nil.
An MCP tool's input schema carries the default from the fragment, and a call
that leaves the argument out replays without it, so binding applies the
default there too. A default binding cannot honour panics in `NewOperation`,
`NewReplyOperation`, `Descriptor` and `Handle`, naming the operation ID and
the field: a value that does not parse as the field's type or that the type
cannot hold (`default:"300"` on an `int8`, `default:""` on an integer), a
default on a `path` parameter or a `required:"true"` one, and a default on a
slice field.

**A handler may build its own typed answer.** `ReplyOperation[In]` declares the
same metadata and response set as `Operation`, and `Handle` takes
`func(context.Context, In, *Meta) (Reply, error)`. `Meta` is the read-only
request snapshot: the client IP, the matched route template and the request
Content-Length (-1 when unknown), taken when the handler is called. A `Reply` is one of `JSONReply`, `EmptyReply`, `BytesReply`,
`StreamReply`, `SSEReply` or `RedirectReply`, optionally wrapped by
`WithHeaders` and `WithCookies`; the set is closed by an unexported marker
method. `NewSSEWriter` builds the event writer over an `io.Writer` and an
`http.Flusher`; `SSEWriter.Send` writes one server-sent event and flushes it,
and the reply path flushes the status and headers once before the event
callback runs. `SSEWriter.SetWriteDeadline` sets the response write deadline
through `net/http.ResponseController`: on HTTP/1.1 a past deadline interrupts a
blocked write or flush so `Send` returns an error, and on HTTP/2 it queues a
reset of the stream, which interrupts the write unless the socket write is
already blocked; a zero time clears the response's write deadline, including a
configured listener write timeout, for the rest of the request, without
clearing the HTTP/2 write-byte timeout, and an underlying response writer
whose chain has no write deadline returns an error matching
`net/http.ErrNotSupported`. It may be called from
another goroutine while `Send` is blocked in a write or flush; `NewSSEWriter`
and `SSEReply` keep their signatures. When the underlying response writer
chain exposes `FlushError() error`, `Send` reports flush errors through
`net/http.ResponseController`, and otherwise flushes through the supplied
`http.Flusher`. A handler clears a per-event deadline after `Send` by calling
`SetWriteDeadline` with the zero time; when a past deadline ends a stream
during drain, the callback returns the error and the connection is abandoned,
so the deadline needs no clearing. The goroutine watching
`Draining(ctx)` must exit when the callback returns, through a local done
channel or `ctx.Done()`, and `SetWriteDeadline` must not be called after the
callback returns, since the response writer is reused afterwards. The data is
split into one `data:` field per line, with CR, LF and CRLF all ending a line. A reply operation implements `Declared` like the simple one; its
descriptor's `SuccessBody` is nil, because each declared response's own
`Structure` describes its body. A JSON answer must declare that `Structure`: the
fragment refuses one that does not, because the entry point would accept any
JSON value there. An octet-stream answer is published as a binary string
whatever its `Structure` names, since that is what the entry point writes.

**A reply is checked against its declaration before anything is written.** The
reply's status must be in the operation's `Responses`, and the kind must match
that response: a JSON body's `reflect.Type` must equal the declared `Structure`
(when the declaration names one) and its media type must be the declared one; an
empty reply needs a body-less response; bytes and streams must carry the
declared media type, and a stream or event stream must carry its callback; a
declared `*/*` on a bytes or stream body accepts the media type the handler
chooses; an event stream needs `text/event-stream` and gets `Cache-Control:
no-store` unless the response declares another value; a redirect needs a 3xx
status, a declared `Location` header and a body-less response. Every dynamic header name
must be declared on the matched response; cookies are always written. A mismatch
is answered 500 and the reply's own answer is never written. The declared static
headers are written first, then the dynamic ones, then the body. A streamed body
that fails after the status has gone out cannot change it: the failure is
recorded and the connection is abandoned, which the recovery layer lets through.

**Errors are declared too.** A module declares its shared answers once as a
common failure set and merges them into each operation with
`Failures(common, specific...)`: an operation's response replaces the common one
of the same status and adds its own. A handler refuses with `Fault`, returned or
panicked; the entry point writes it only when the operation declared that
status, and answers 500 otherwise. A returned error stays in `Problem.Cause`
(the adopted problem's own cause when it has one, the returned error
otherwise, the 500 fallback included) and never in the default body, and it
leaves one record on the request's logger with `operation`, `status` and
`error`. `DefaultFailureGrade` grades it: Debug when the request context has
ended and the error matches `context.Canceled` or `context.DeadlineExceeded`,
or when the answer is a declared 503 and the error matches `ErrDraining` (a
planned stop); Error when the status falls back to 500; Warn for a declared
5xx; nothing for any other declared status. A module delivering the optional
`FailureGrader` grades it instead: it is handed the request context and a
`ReturnedFailure` (operation ID, answered status, whether that status is
declared, the returned error), returns the level and whether to write the
record, and may defer to `DefaultFailureGrade`; the message and the three
attributes stay this module's. When the status falls back to 500 and the
failure is not a cancellation after the request context ended, a fixed-type
entry without the error's text goes into gin's error list whatever the grade.
Only a failure an `Operation` or `ReplyOperation` handler returns is graded:
binding refusals, `Fail`, panics and reply defects keep their own records. The
record is written even when the response had already started, and the
undeclared-header defect path keeps its own single record. A fault's `Headers`
are written only when the
matched response declares each name; an undeclared one is a 500. A failure's
problem `Extensions` are written beside the five reserved members. Under the
default `ProblemDocument` shape, or a shape whose `_` field is tagged
`additionalProperties:"true"`, any member name goes; under any other declared
shape each name must be one of the shape's JSON member names, and an
undeclared name or a value that does not encode as JSON is a 500 too, on a
returned failure and on a declared fault panic alike. A member named like a
reserved one is dropped, not refused. The recovery layer honors a fault panic on a
bound operation the same way; a fault panic on a route without a declaration is
a defect. The error body's shape is a declaration as well: `ErrorShape` names
the media type and type the entry point writes, defaulting to the problem
document. A host delivering its own `ErrorResponder` declares that responder's
shape in its error responses, so the contract keeps describing what is written.
A fault's `Type` is what a frontend can render by code: the web package
`@speed/api-client` parses only type values of the shape
`urn:speed:<module>:<code>` into a module code (`<module>.<code>`, dashes
normalized to underscores) and degrades every other type to
`client.http.<status>`.

The declaration types are plain structs, `reflect.Type` values and generic
handler signatures, so this package still imports only the standard library.
`ProblemDocument` is the declared JSON shape of the problem response, the
counterpart of `Problem` (the value a handler fills in). It is open to
extension members: `json.Unmarshal` decodes the five reserved members into its
fields and every other top-level member, raw and with its name compared
case-sensitively, into `Extensions`; `json.Marshal` writes them back beside the
reserved ones. Because it implements `json.Marshaler` and `json.Unmarshaler`, a
host's own error shape does not embed it, since the promoted methods would hide
the host's own members; the shape declares the reserved members it needs as its
own fields.

The API is the package's godoc, plus the runnable examples in `example_test.go`.
Read `Middleware`'s field comments before adding a seat to a layer.

`RouteGuard` is the route-level counterpart of `Middleware`: a mounting module
wraps the routes of one group with it when the group's address has to agree with
a fact the entry point does not know, and the module that knows the fact
delivers it as a capability. `TenantAdminRouteGuard` is the second capability
for the tenant management surfaces, whose rule is the same identity check plus a
refusal of the platform domain; it is separate because the tenant-scoped groups
that manage the system tenant itself must not refuse it. The tenant capability
delivers both this way; the mounter applies `RouteGuard` to tenant-scoped groups
only, so a platform route that names a tenant as its data is not wrapped, and
the two tenant management modules apply `TenantAdminRouteGuard` themselves.

## Boundaries

- **The root package adds no dependency of its own to gin's and config's.**
  Every module that registers a route imports this package, so a dependency
  added here lands in the dependency list of all of them. What already reaches
  them from here is gin's closure and what reading
  configuration costs: the input items are declared to `pkg/config` and the
  endpoints are read through its reader, so config's parsing libraries are in
  the closure too. It also imports `pkg/i18n`'s root package — for the optional
  `Localizer` that renders this module's own refusals and the optional `Resolver`
  that names the language those responses are written in — which depends on the
  standard library only, so that too adds nothing of its own. It imports
  `pkg/clock` for the optional clock the drain-timeout is measured on; that
  package depends on `pkg/core` and the standard library only, so it adds
  nothing either. `deps_test.go`
  holds the budget — the standard library, this repository's modules, config's
  closure and gin's closure, each read as it stands — and the extra closure a
  subpackage contributes when it bridges a library the root package does not
  reach. Every such subpackage is named in the test's `subpackagesInBudget`, so
  one that brings a library is a deliberate edit there rather than something a
  change slips through; the `./...` scan is what forces it to be named. The test
  fails on the first package outside the budget. An OpenAPI parsing library is
  such a package: `Spec` is checked for its shape and nothing else.
- **gin is the surface.** A route's handlers and a layer's `Handler` are
  `gin.HandlerFunc`s, and routing, the middleware chain and rendering are gin's.
  `BindJSON` is the one body-binding entry point this module adds: it binds
  through gin's own binder and turns the binder's failures — and a `dst`'s own
  `Validate` — into the entry point's error shape (413, 400 or 422), so the
  classification is one place rather than one per handler. On a decoded body it
  reads to EOF after binding, so a corrupt gzip or deflate ending is a 400 and a
  bound met while draining a 413, each recorded once. Beyond it, a helper
  that decodes a body, validates one or renders a response is the shape to
  reject, and so is an exported setting that changes how gin binds. The engine is
  internal: a registrant goes through `Endpoint` and never holds it.
- **gin's process-wide state is the host's, apart from the mode.** This module
  puts gin in release mode, because gin's debug mode prints for every route
  registered and those lines would bypass the logging module. It does not touch
  the decoding options, the validator or gin's writers. These can only be
  observed in a process that has built no engine yet, which is why
  `TestGinsProcessWideSettings` re-executes the test binary (see `TestMain`).
- **gin's recovery middleware is not installed.** It swallows
  `http.ErrAbortHandler` and ends the response as an empty 200. The panic
  fallback is a gin handler on the engine, once per endpoint, inside the observe
  stage and outside every layer that can refuse a request, and it lets
  `ErrAbortHandler` through. A panic raised by an observe-stage layer itself
  runs outside the fallback: it reaches `net/http`, which closes the connection
  and writes a record through the endpoint's configured logger. The assertion
  that matters is on a real connection
  (`TestAnAbortedConnectionIsNotAnsweredAsASuccess`): a recorder has no
  connection to abandon.
- **Every error response goes through one place.** `Fail`, the answer to a
  request that matches no route, the answer to a disallowed method and the
  fallback's answer to a panic all end in `respondProblem`, which hands the
  `Problem` to the delivered `ErrorResponder` or writes the default shape. Code
  in this package that calls `WriteHeader` for an error itself is the shape to
  reject. A response that has begun to go out is left as it is: `Fail` and the
  fallback both read gin's writer (`Context.Writer.Written`), and the fallback
  writes its 500 only when nothing has been committed.
- **The body-limit layer answers an over-limit read itself.** On a request
  that matched a route, the layer snapshots the response headers before it
  hands the request on. The first read past the endpoint's `max-body-bytes`,
  or past `max-decoded-body-bytes` on a decoding endpoint, made before the
  response is committed turns everything written afterwards through
  `c.Writer` (status, header changes, body, flushes) into nothing, and the
  inner chain sees a written 413. Once the chain returns, the layer puts gin's
  writer back, resets the response headers to its snapshot and answers 413
  through `Fail` with that read's `*http.MaxBytesError` as `Cause`. The 413
  carries no header the handler or an inner layer set, whether before or
  after the crossing or through a `Header()` map kept from earlier; a header
  an outer layer set before the request reached this layer stays. The
  crossing read may run on another goroutine, so it only marks the crossing
  and never touches the headers. No handler recognises the error to get the
  status right: a `ShouldBindJSON` overrun is a 413, not a 400. A response
  already committed when the read crossed the limit, or committed past the
  layer's writer through `Unwrap` or a hijack, is left as it is. A request that
  matches no route, or whose method the path does not allow, is never answered
  413 by this layer, not even for a declared `Content-Length` over the limit:
  its body is still bounded and the answer is the 404 or 405.
- **A 401 that asks for a step-up is marked, not told apart by its status.**
  `MarkStepUp` and `IsStepUp` carry one boolean on the gin context, and `Fail`
  sets it for every 401 whose type is `TypeStepUp`. Every writer of that answer —
  the mount helpers, the step-up guard (`pkg/authn/guard`), the admission layer
  and a typed handler's fault — ends in `Fail`, so none of them calls
  `MarkStepUp` itself and a path added later is covered. The untyped 401s are
  not this answer: the gateway's 401 for a request that carried no credential,
  and the step-up guard's 401 for a request with no identity, carry no type, so
  a layer that charges a source by outcome charges both like a refused
  credential. A layer that charges a source by outcome reads the mark so that a
  handshake is not charged as a refused credential. The marker says nothing
  about any other status; a layer reading it still decides on the status, and
  only a 401 consults the mark.
- **This module renders the refusals it produces itself.** The six refusals it
  writes on its own — the 404, 405, 413 and 500, and the decoding layer's 400
  and 415 — carry their title as finished
  text, rendered here from this module's own catalog under `http.<status>` keys
  through the optional `Localizer`. The text is finished before the `Problem`
  reaches whichever shape writes it, because the module that decides the shape
  of an error response carries no language. With no localizer assembled, or with
  a key no catalog carries, the title is `net/http`'s standard text for the
  status. With a `Resolver` assembled, the default shape also names the language
  it wrote in a `Content-Language` header; with none it writes no such header.
  The catalog is an `i18n.Catalog` resource declared in `Module`, in the
  same `locales/{tag}.json` shape another module declares, and the engine merges
  it with the rest. A problem this module did not produce — one a layer or a
  handler raises through `Fail` — is left as its author wrote it: this module
  renders its own messages and no others.
- **Paths are in the form gin keeps them.** `Route` refuses, by panicking at
  the call, a path that gin would rewrite (`x`, `/a//b`, `/a/../b`), because a
  layer that compares `Context.FullPath` with the registered path — an
  authentication exemption, an audit match — would otherwise never match.
- **Route matching is gin's, and its rules are pinned by a test, not promised
  by this module.** At one position a static segment wins over a parameter. A
  catch-all cannot share a position with either: the registration is refused as
  `ErrRouteConflict`, so there is no precedence between a parameter and a
  catch-all. gin's backtracking is incomplete: when the request's value equals
  a static segment that has parameter children, gin does not fall back to the
  parameter route at that position. With `GET /trains/:target/status` and
  `GET /trains/segments/:id/detail` registered, `GET /trains/segments/status`
  is a 404, and nothing at startup says the first route cannot be reached for
  the value `segments`. A static segment without such children does fall back:
  with only `GET /trains/config` beside the parameter route,
  `GET /trains/config/status` is answered by `/trains/:target/status`. gin
  keeps one tree per method, so a static segment under another method shadows
  nothing. This module does not compare routes for shadowing, so keeping the
  paths of one position apart is the route author's job.
  `routematch_test.go` pins these facts through `Endpoint` and `Serve`; a gin
  upgrade that changes one fails it, and the route engine section of
  `design-http.md` changes with it.
- **No knowledge of any capability, and no interpretation of a layer.** The
  ordering reads the declared stage and the capability tokens, and nothing else:
  a `switch` on a concrete token, or anything else that reads what a layer
  stands for, is the shape to reject. The stage is a category the layer itself
  named, not a capability this module recognized.
- **The root package registers the module at init time, and registering opens
  nothing.** `ModuleName` is the name a host takes the module into a command
  by; a module only takes part in a run when a command names it.
- **The exported surface is pinned.** `surface_test.go` holds a golden list of
  the root package's exported declarations, and compile-time assertions that the
  surface is expressed in gin's types; adding a declaration is a deliberate
  edit to that list rather than something a change slips through.

## Stages

A layer declares the stage it belongs to, and the chain runs the stages in the
order they are declared — outermost first — so the boundary between two
categories is fixed by this module and does not move when a module is added or
removed. The stage is required: registration refuses the zero value and any
value that is not a declared stage, because a layer that left it out would
otherwise run in a category nobody chose.

The stages, and what each lets the layers inside it rely on:

- `StageObserve` sees every request and refuses none; it may time, trace and
  bind fields into the context, and everything inside it relies on having been
  reached by every request.
- `StageGuard` protects without knowing the caller. By the time it runs a panic
  is already answered and the body is not yet bounded or decoded — bounding,
  and decoding on an endpoint that accepts encoded bodies, start at the
  identify stage. It refuses on what it can see without reading the body: an
  address, a header, a CORS preflight.
- `StageIdentify` settles who the caller is and which tenant the request is for;
  from here inwards the body is bounded. Its refusals are 401, 404 and 503.
- `StageThrottle` applies quotas to an identity or a tenant that is already
  settled; its refusal is 429.
- `StageRecord` records what passed admission and refuses nothing, so a refusal
  by an authorize layer inside it is recorded.
- `StageAuthorize` decides on a settled identity; its refusals are seen by the
  recording layers inside it.

Within a stage, `After` and `Before` are hard constraints and `Order` is an
integer that only picks among the places they leave open: a smaller value comes
out further out, the zero value is no preference, and a value is compared only
among the layers of one stage. Two layers sharing a value carry no order between
them and are separated by registration order, with nothing reported or failing.
`OrderOutermost` and `OrderInnermost` are the extreme values, for a layer that
must not be overtaken by an ordinary one. A cross-stage `After` or `Before`
holds only when it agrees with the stage order; one that points against it fails
the startup (`ErrStageConflict`), so the boundary cannot be moved by an edge.

## Shape of a module

A module takes the `Router` capability up in its `Init` callback, looks an
endpoint up by the name configuration gave it, and binds routes and
middleware layers there. A layer declares the stage it belongs to, and within
that stage states what it stands for with `Provides`; the `After` and `Before`
of the other layers name those statements. The fields belong together: a layer
that declares a position without saying what it stands for gives the next layer
nothing to point at, and a layer that leaves the stage out cannot be registered
at all. A layer that refuses a request sets the response headers the refusal
needs and then calls `Fail`.

```go
package catalog

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// Catalog is what this module delivers, and what another module's layer can
// place itself relative to.
type Catalog interface{ catalog() }

// Module wires this package's route and the layer guarding it.
func Module() core.Module {
	return core.Module{
		Name:     "catalog",
		Provides: []core.Provision{{Token: (*Catalog)(nil)}},
		Init: func(_ context.Context, reg *core.Registry, _ any) error {
			router, err := core.Resolve[speedhttp.Router](reg)
			if err != nil {
				return err
			}
			endpoint, err := router.Endpoint("public")
			if err != nil {
				return err
			}

			endpoint.Route(http.MethodGet, "/things", listThings)

			// The layer belongs to the identifying stage and stands for this
			// module's capability, so it sits inside the gate's middleware.
			// The anchor is the gate module's own interface type, taken from
			// its interface package: the ordering matches tokens by type
			// identity, so an interface declared here with the same methods
			// would be another type, stand for no layer, and place nothing.
			endpoint.Use(speedhttp.Middleware{
				Name:     "catalog-access",
				Stage:    speedhttp.StageIdentify,
				Provides: []core.Token{(*Catalog)(nil)},
				After:    []core.Token{(*authn.Gate)(nil)},
				Handler:  access,
			})
			return nil
		},
	}
}

func listThings(c *gin.Context) { c.JSON(http.StatusOK, []string{"a", "b"}) }

// access refuses a request that carries no credentials and hands the rest on.
func access(c *gin.Context) {
	if c.GetHeader("Authorization") == "" {
		c.Header("WWW-Authenticate", "Bearer")
		speedhttp.Fail(c, speedhttp.Problem{Status: http.StatusUnauthorized})
		return
	}
	c.Next()
}
```

`net/http` keeps its own name outside this package and the parent package takes
an alias, which is the direction the package documentation gives an external
file. A module written inside this package uses the other direction.

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make test-race
make lint
make check
```

CI runs the segments of `make check` as parallel jobs.
This capability directory alone, inside the `pkg`
module:

```
go -C pkg build ./http/...
go -C pkg vet ./http/...
go -C pkg test ./http/...
go -C pkg test -race ./http/...
```

The tests bring up their own assemblies and ask for no service, no database and
no environment: the Go toolchain is the whole of what they need installed. Two
of them start a process of their own — `go run` of `testdata/rootimport`, the
program whose only import from this module is the root package, and the test
binary itself for gin's process-wide settings — so they need the `go` command
on the `PATH`.
