# pkg/log

The logging module: the capability modules take up from each other, the
handler chain the configuration assembles, the redaction layer every record
passes through, the storage of a logger in a context, and the transport that
records every outbound HTTP request.

Everything lives in the root package, because the built-in formats and
destinations use the standard library alone: this module binds no third-party
implementation a subpackage would have to isolate. What its dependency list
carries beyond the standard library arrived through `pkg/config`, which parses
the command line and the config sources. `internal/loghost` is not part of the
product — it is the child-process host this module's end-to-end cases drive.

The API is the package's godoc.

## Boundaries

- **The formats and the destinations are closed sets, and widening one is a
  code change in this module, not an extension point.** A name outside its
  set is rejected by a `switch` that returns a sentinel listing the legal
  values (`pkg/log/chain.go` `encoderFor`, `pkg/log/writer.go` `openWriter`).
  Nothing arrives by import, resource or registration.

- **The redaction mechanism lives here; no rule does.** The rule set starts
  empty, and a registration through `Redaction` is the only thing that fills
  it (`pkg/log/rules.go` `emptyRuleSet`, `AddKeys`, `AddPattern`). A change
  that registers a sensitive key name or a value shape on anyone's behalf is
  the shape to reject: which names and shapes are sensitive in a process is
  knowledge this package does not have. The matcher constructors
  (`LiteralMatcher`, `URLUserinfoMatcher`, `AuthSchemeMatcher`,
  `BearerTokenMatcher`, `KeyValueMatcher`) build a `Matcher` and register
  nothing; a shape whose boundary no standard fixes, such as which query keys
  carry a secret, gets no constructor.

- **The calling surface is the standard library's `*slog.Logger`; this
  package defines no logging API of its own.** A call site writes through
  `*slog.Logger` and depends on `log/slog` rather than on this project
  (`pkg/log/log.go`). What is exported here besides that is the capability
  itself, the schema a host declares its configuration in, `Transport`, and
  the redaction helpers `RedactString`, `RedactWith` and the matcher
  constructors, and `ArchivesInWriteOrder`, which lists a file destination's
  files oldest write first — not a wrapper over the standard library's types.
  `Transport` is not a logging API either: it is the rule for outbound HTTP
  requests, written once (next bullet). `RedactString` applies the registered
  value-shape rules to a string outside a record, with no key path for the
  key-name rules. `RedactWith` applies only the matchers its caller passes,
  through the same span merging and `MaskedText` replacement, and neither
  reads nor changes the rule set (`pkg/log/redact.go`): it is not a logging
  rule, no record and no later `RedactString` call sees its matchers, and it
  does not stand in for `AddPattern`.

- **The prune judges an archive's age by its name; `ArchivesInWriteOrder`
  orders by modification time, and the two are not merged.** The name carries
  the local time of the rotation, which is what retention asks and survives a
  copy, but it repeats and runs backwards when a clock is set back, and within
  one second `-1` sorts before the plain name and `-10` before `-2`. Only the
  modification time gives the write order; the name's stamp and numeric
  sequence break ties (`pkg/log/order.go`, `pkg/log/prune.go`). A change that
  sorts the prune by modification time, or the listing by name, is the shape
  to reject, and the archive name format stays as it is.

- **Every outbound HTTP request is recorded, and the record carries no query,
  no header and no body.** `Transport` wraps a client's transport and writes
  one record per call: `method`, `host`, `path` (never the query),
  `http_status` where a response came back, `outcome` (`ok` for a 2xx and for
  a 304 that answers a request carrying `If-None-Match` or
  `If-Modified-Since`, `failed` otherwise), `duration_ms`, and, when the call
  produced no response, the `cause` underneath net/http's `url.Error` — never
  that wrapper's own text, which quotes the request URL including the query
  (`pkg/log/transport.go` `Transport`, `causeOf`). The query is where an
  authorization code, a token and a state travel; a header or a body carries a
  token, a cookie, a signed assertion or a message body. None of them reaches
  a record. The record is written through the logger in the request's context
  (`FromContext`), so it lands on the configured destinations; a call site
  wraps the transport its client already holds, because a client left
  unwrapped makes its calls unrecorded and no layer reports the omission.

- **The chain is ordered level, then redaction, then fan-out, and no logger
  derived from it slips past the redaction layer.** That layer implements
  `WithAttrs` and `WithGroup` and passes both on (`pkg/log/redact.go`); a
  derived handler that reaches the downstream without it is the shape to
  reject. One record is judged once, ahead of the fan-out, so every
  destination and format gets the same judgement.

- **This module's name is the exported constant `ModuleName`, and it is what
  a host writes to take the module into a command** (`pkg/log/module.go`). A
  command takes modules in by name, so the value is part of the assembly
  surface: changing it changes every host's command tree, and spelling it as
  a literal at an inclusion site goes on compiling after a rename while
  leaving the module out of that command. It is not the configuration
  namespace, which happens to read the same and is its own constant in
  `pkg/log/config.go`.

- **The attribute key a `Named` logger binds and the text a masked value
  leaves in its place are exported constants — `ModuleAttrKey` and
  `MaskedText` — and changing either value is a host-visible change**
  (`pkg/log/module.go`, `pkg/log/rules.go`). They are read off the records
  the chain actually writes, by this module's cases and by a host's, so a new
  value ships with a `!` footer or a release-note entry, and neither value is
  spelled a second time inside this module.

- **A module's background work carries the logger the module puts in, not
  one the lifecycle context brings.** `core` hands the context the host gave
  `Drive` to `Prepare` through `Serve` unchanged, and a copy without
  cancellation to `Stop` and `Close`; it puts no logger in. `FromContext` on
  such a context returns whatever the host put there, usually `Default()`,
  which writes to standard output. A module that starts background work from
  it first calls `ContextFor(ctx, reg, module)`, which is `NamedFor`
  followed by `WithLogger` and, when the logging capability is absent, hands
  `ctx` back unchanged together with `core.Resolve`'s error
  (`pkg/log/named.go`).

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make lint
make check
```

CI runs the segments of `make check` as parallel jobs.
The suite includes the end-to-end cases in
`internal/loghost`, which build that host and run it as a real child process;
the tests need nothing installed beyond the Go toolchain.
