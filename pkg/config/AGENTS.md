# pkg/config

The configuration module: it collects what every other module declares it
needs, reads the primary source, applies the environment and command-line
layers over it, and hands each module its own values back.

The root package carries the declarations, the manifest and the layers,
and defines the `Source` and `Format` extension points and the `Defaults`
resource. Concrete transports and formats are subpackages: `source/file`,
`format/json`, `format/yaml`.

The API is the package's godoc, the root package's and each subpackage's.

## Boundaries

- **The root package carries the parsing tools, and nothing else
  third-party.** Command-line parsing, the command tree, layering and type
  conversion are delegated, and those imports sit here because the manifest
  and the command tree do. Every module that declares configuration imports
  this package, so that budget is spent for all of them at once; spending it
  again on anything else needs the same kind of decision that spent it the
  first time.
- **A transport or a format still belongs to the subpackage that needs it.**
  The split exists so a host that configures itself in JSON carries no YAML
  parser, and delegating the parsing does not change that.
- **A transport or a format reaches the assembly by being imported**, as a
  resource of a module registered in `init`. Nothing about it is named in
  the root package.

```go
import _ "github.com/vislake/speed/pkg/config/format/yaml"
```

- **This module depends on `pkg/core` and on nothing else in the
  repository.** Its loading runs before assembly begins, so anything it
  required from another module would have to exist before configuration
  does.
- **The command tree is the host's.** Nothing here names a subcommand, and
  no module contributes one: which commands exist, and which modules each
  one includes, is written in the host's `main`. A node may instead be a
  client command, a leaf that includes no module (`Command.Client`). The
  command-line library adds `help` and `completion` to the root, and the
  hidden completion request command (`__complete`, alias `__completeNoDesc`)
  on a run that asks for it. `App.WithoutCompletion` keeps `completion` and
  the request command off the tree: those words are then whatever the root
  makes of a word it does not declare, an unknown command under a server or
  grouping root and a positional argument of a client-command root.
- **The root package registers one module, `config`, and it declares only
  the delivery of the reader** (`pkg/config/module.go`): no callback, so no
  `New` and no `Prepare`, no `Resources` and no `Exclusive` claim. Loading
  runs before assembly, so `Execute` supplies the reader to it by name,
  `ModuleName`, before the drive begins. Without an exclusive claim the
  closure of a module that requires the reader takes it in, so a reader
  nobody supplied fails the startup, saying the module has no `New` and was
  handed no instance. A registry made with `core.New` registers
  `config.Module()` by hand ahead of `NewApp`, which panics without it.
  Transports and formats register one module each, carrying only
  `Resources`.
- **No value is interpreted on a module's behalf beyond the constraints it
  declares.** The declaring module gets its own values back and decides what
  they mean. The one exception is `Item.Constraints`: a closed set of checks
  on a single leaf's value (`Range`, `OneOf`, `Positive`, `NonEmpty`) that
  `Decode` applies after converting the leaf. Rules across keys stay in the
  module's `Prepare`, and failures are not collected across modules: `core`
  stops at the first module that fails (ADR-config-value-constraints).
- **A declared namespace is a section even with no input items under it.** A
  module whose items have all moved to the settings store still owns its
  namespace: a source that writes a key under it is refused by that key's full
  path, not by the namespace alone. A section and another module's input item
  may not share a path, since no source can read one path as a value on one
  side and a section on the other; two modules sharing a namespace may, since
  that only divides paths between them.

## Preludes

A server command may run one host step between loading and the drive,
declared with `Command.Before` (`pkg/config/command.go`). The decision is
`docs/adr/adr-command-pre-drive-hook.md`.

```go
type Prelude func(ctx context.Context, r Reader) (release func(), err error)

func (c *Command) Before(p Prelude)
```

- **When it runs.** For a selected server command, `Execute` reads the
  primary source and writes the unclaimed-variable and sensitive-source
  diagnostics, runs the preludes on the command's path from the root down,
  then supplies the reader and drives. No module has run `Prepare`, `New` or
  `Migrate` yet. A selected client command, help and completion run none.
- **What it gets.** `Execute`'s context and the reader the run is about to
  supply, the same one `EffectiveLayer` answers for.
- **Failure.** A prelude's error stops the run before the drive: later
  preludes do not run, the reader is not supplied, the releases of the
  earlier preludes are called in reverse, and `Execute` returns an error that
  names the declaring command and wraps the prelude's error with `%w`. This
  package adds no sentinel for it. A release returned together with an error
  is not called; the prelude gives back what it took before returning the
  error.
- **Release.** Every release a prelude returned is called after `Drive`
  returns, in reverse order, whatever the drive's outcome, and also while a
  panic from a prelude, from Supply or from the drive unwinds; a release that
  panics does not stop the others, each still called once, and the panic then
  propagates. A nil release means there is
  nothing to release.
- **One per node, never on a client command.** A second `Before` on one node,
  a nil prelude, `Before` on a client command and `Client` on a node that has
  a prelude panic. A node with a prelude whose subtree holds no server command
  fails `Execute` while the tree is assembled.
- **The participating set does not change.** The tree decides which modules
  run; a module that should sit out says so in its own `Prepare`.
- **One path.** A host started in process (a test harness calling the host's
  start function) builds its registry and `App` and calls `Execute` the way
  `main` does; no other entry skips or reorders a step. A host that computes
  its primary content itself delivers it as a `Source` resource on the run's
  registry, selected by the locator's scheme.

## Client commands

A command-tree node is either a server command or a client command. A server
command includes modules, loads configuration and drives the registry; a
client command does none of these. It is a leaf with arguments and positional
arguments of its own, declared by `Command.Client` (`pkg/config/clientcmd.go`).

- **A client command is declared once, on a node that has nothing under it.**
  It must have no subcommands, no inclusions, no `Do`, no `Before` and no
  `Describe` when `Client` is called, and nothing may be added to it
  afterwards. Violating
  either side, or calling `Client` twice on one node, panics at the call site:
  these are programming errors, like two subcommands with one name.
- **`Params` follows a `Mount`.** The carrier struct is read for its field
  structure and its defaults, and the field names reach paths and environment
  names by the same rules. A nil or non-struct `Params` is `ErrInvalidSchema`,
  as a `Mount` value is.
- **Sources are the command line and the environment only.** `Origins` is
  stated for every leaf and may hold only `OriginFlag` and `OriginEnv`. An
  environment item pins its `EnvName`; nothing is derived, because a client
  command has no configuration path to derive from.
- **Every leaf has exactly one source.** A leaf is either an `Items` entry or
  the target of an `Arg`, never both and never neither.
- **Positional arguments follow `Args` order.** Required ones come before
  optional ones. `Variadic` is allowed only on the last argument, whose leaf
  must be a list of strings; a plain argument must be a scalar. A repeated or
  unmatched `Arg.Path` and an empty `Arg.Name` are `ErrInvalidSchema`.
- **Flag names are per command.** A long or short name needs to be unique only
  on its own command, and may not be `--help` or `-h`. Environment variable
  names may be shared across client commands, but not with a name the full
  manifest reads or with `<PREFIX>_CONFIG`; that collision is
  `ErrConfigConflict`.
- **The specification is judged from `Execute`.** `validateClients` runs in
  `compile`, in the phase of the other schema checks, because the full manifest
  is the only thing that can judge an environment variable name collision. The
  errors surface from the run, not from `Client`.

## The host defaults document

A host may compile one configuration document into its binary and deliver it
as a `Defaults` resource on a module it registers. It is a second source for
the default layer, below the primary source and above each module's prototype
field values. It is not a second primary source: a run still has at most one
primary config source.

- **At most one per run.** Two declarations fail the startup with
  `ErrConfigConflict`, naming both modules.
- **Format.** `Defaults.Format` names a registered `Format`, matched exactly
  after folding to lower case, the same way the primary source's name is
  matched. There is no content sniffing; an empty or unknown name is
  `ErrUnknownFormat`, and data the parser refuses is `ErrMalformedConfig`.
- **Keys.** The document is judged like the primary source: a key no module
  declares, or one the owning module does not accept from the primary source,
  fails the startup. A container leaf it gives replaces the prototype's whole
  value, and a primary source giving the same leaf replaces the document's
  whole value; no layer merges inside a container. A member no field of a
  struct inside a container answers for fails the startup too: those names are
  not in the manifest, so the decoder is the only place that can see them.
- **Required.** The document satisfies `Required`: naming a value here is
  the host declaring it, the same act as writing the key in the configuration
  file. A key written as null gives nothing and satisfies nothing. A value
  only the prototype supplies never satisfies `Required`. A required item the
  document supplies carries no required mark in the help output, because
  leaving the argument out starts the run; its value is rendered as the
  argument's default the way any other default is.
- **No new dependency.** The document arrives as bytes and leaves through a
  registered `Format`. Adding this resource imports nothing, and the root
  package still carries no third-party dependency of its own.
- **The content is the host's business.** This module applies the document to
  the keys the manifest carries. It does not know any module's topology, does
  not interpret what a container holds, and names no module in the document.

## Containers from the environment

A map or a list of structs may declare `OriginEnv`. The variable carries one
JSON value and replaces the whole container: it is not a patch over the
prototype or over a file, the same all-or-nothing rule those layers follow.
The command line still cannot give a container; declaring `OriginFlag` on one
is an `ErrInvalidSchema` at collection, because there is no form it could take.

Decoding is strict and exact. A member must name a field by the container
decoder's rules (`config` tag, then `json` tag, then the lower-case kebab field
name), and no other spelling is accepted; a member no field answers for fails
the startup naming the variable and the item. A map's keys are its data and are
taken as written. An empty variable is the empty list or map; a struct has no
empty form and an empty variable for one is `ErrTypeMismatch`. A sensitive
container's failure names the variable and the item without repeating the value.

## Provenance query

The package exports a read-only query about where a value came from:

```go
func EffectiveLayer(r Reader, path string) (Layer, error)
```

It reports the layer a declared input item takes its effective value from,
for the reader `Load` or `LoadWith` returns or `Execute` supplies:

| Constant | Layer |
|---|---|
| `LayerDefault` | the host defaults document, or the prototype field value |
| `LayerPrimary` | the primary config source |
| `LayerEnvironment` | the environment |
| `LayerCommandLine` | the command line |

The query reports the layer alone, never the value, so a sensitive item can be
asked about without its value entering the answer. Its answer follows the order
`Decode` reads -- the command line, the environment, the primary source, the
default layer -- and comes from the same per-layer reads, so the two cannot
disagree. A path no module declares is an error rather than the default layer.
The reader must be one this package produced; a `Reader` delivered by another
provider cannot answer the question.

A client command asks the same question about one run of its own:

```go
func InvocationLayer(in Invocation, path string) (Layer, error)
```

It reports `LayerCommandLine` for a leaf a flag or a positional argument gave,
`LayerEnvironment` for one the environment snapshot gave, and `LayerDefault`,
the `Params` field value, for one neither gave; a client command has no primary
source, so it never reports `LayerPrimary`. A value given empty counts as
given, so the answer tells an empty value from an absent one for a field of
any type. The answer comes from the same per-source reads `Invocation.Decode`
uses, and carries no value. `path` is relative to the carrier struct, like an
`Items` key or an `Arg.Path`; a path that is not a leaf of the command is an
error, and so is a nil `Invocation` or one this package did not hand to the
action. The query is a function rather than a method because a method added to
`Invocation` would break every other implementation of the interface.

## Errors

Every failure this package reports is classed by a sentinel in `errors.go`,
matched with `errors.Is`. A failure tied to one key is also a `*KeyError`,
read with `errors.As`:

```go
var ke *config.KeyError
if errors.As(err, &ke) {
	log.Printf("%s (layer %d): want %s", ke.Path, ke.Layer, ke.Expected)
}
```

- **Which failures carry one.** `ErrUnknownKey`, `ErrTypeMismatch`,
  `ErrMissingRequired` and `ErrConstraintViolated` as this package produces
  them, and `ErrMalformedConfig` for a path a document gives twice (`Spelled`
  holds both spellings), from the primary source, the host defaults document,
  the environment, the command line, `Reader.Decode` and `Invocation.Decode`.
  The primary source and the host defaults document report every key-level
  problem they have in one go: one problem comes back as its `*KeyError`
  itself, two or more as an `errors.Join` of them in walk order (keys sorted
  within a section, depth first). A document that does not parse, a command-line syntax error and
  `ErrUnknownCommand` carry none, and neither does an error another module
  builds around one of these sentinels.
- **The text does not change.** `Err` is the error this package would report
  without the struct; `Error` and `Unwrap` hand over to it, so the text is
  `Err`'s and `errors.Is` on the sentinel or `errors.As` on an underlying cause
  work as they do on `Err`. A chain holds one `*KeyError` from this package;
  each member of the error `Decode` joins, and of the error a document
  validation joins, is such a chain.
- **A sensitive item's value stays out.** `Redacted` is true and `Value` is
  empty, the same rule that keeps the value out of the text.
- **`Layer` is 0 where no layer applies**, as for `ErrMissingRequired`. A
  conversion failure in `Reader.Decode` reports the layer the value took effect
  from, out of the same per-layer reads as `EffectiveLayer`; one in
  `Invocation.Decode` out of the per-source reads `Decode` itself uses.
- **`Path` is empty when no input item is named**: a flag no item declares,
  or `--config` on a command with only client commands under it.

## Unknown commands

A word in a command position of a server or grouping command that names no
command of the tree is `ErrUnknownCommand`, wrapping the command-line
library's own error, whose text names the command path. The completion
commands belong to the command-line library and are not classified. So is
`help <topic>` when the topic names no command, and an unknown word given
with `--help` or `-h` on a server or grouping command: the library alone
prints the parent's help and returns nil there, which leaves a host nothing
to map to a usage error. A client command has no subcommands, and a
positional argument beyond the ones it declares stays
`ErrMalformedCommandLine`.

## Value constraints

`Item.Constraints` lists checks on the leaf's own value, applied in order
after the value is converted (`pkg/config/constraint.go`).

- **The set is closed.** `Constraint` has unexported methods only, so the four
  constructors are the only way to get one. A rule a constructor cannot state
  belongs in the module's `Prepare`.
- **Whether a constraint fits its leaf is judged at collection.** `Range` and
  `Positive` take integer, unsigned and floating-point leaves, `time.Duration`
  included and compared in nanoseconds; `OneOf` takes string leaves;
  `NonEmpty` takes string, string-list and container leaves; a pointer leaf
  is judged by the type it points to. A constraint that does not fit, a nil
  constraint, a `Range` whose lower bound exceeds its upper bound or whose
  bound is NaN, and a `OneOf` with no values are `ErrInvalidSchema`. This
  covers client command items too, since they are expanded by the same code.
- **Every value is checked, whichever layer gave it**, the prototype default
  included. Not checked: a leaf no layer gave whose default means unset (a
  nil pointer), and a missing required leaf, which reports
  `ErrMissingRequired`. Comparison never rounds the leaf's value.
- **Constraints are judged where `Required` is.** The reader judges them for
  the modules this run includes at run level only; a client command judges
  every leaf. A positional argument's leaf is not in `Items`, so it has no
  constraints.
- **`Decode` checks every leaf before it returns.** The failures of all leaves
  (type mismatch, missing required, constraint violation) come back as one
  `errors.Join`, in the carrier struct's field order, even when there is only
  one; nil when there is none. Each is a `*KeyError`; a violation unwraps to
  `ErrConstraintViolated`, names the requirement it failed and carries the
  value in the help output's default form, except for a sensitive item, whose
  value is left out and marked redacted. After an error the leaves that
  decoded hold their decoded values and only the failing leaves are reported;
  the value of a failing leaf is unspecified. `Invocation.Decode` follows the
  same rules.
- **A module that turns itself off on `ErrMissingRequired` decodes that item
  alone.** `errors.Is` matches the joined error as soon as one member is a
  missing required item, so the other leaves' failures in the same `Decode`
  would fall into the "absent" branch with it. The modules in this repository
  that branch on it decode a struct holding only that item.
- **Nothing is collected beyond one document or one `Decode`.** Validating a
  document reports all of its key-level problems at once (a single problem is
  not wrapped in a join); separate documents and separate modules are still not
  pooled, the command line still stops at its first unknown argument, and
  `core` still stops at the first module whose callback fails.

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make lint
make check
```

CI runs the segments of `make check` as parallel jobs.
The subpackages are covered by the same
commands; nothing needs to be installed beyond the Go toolchain.
