# pkg/sandbox

The agent sandbox capability: a caller declares an isolated compute instance,
runs commands in it, streams their input and output, moves files in and out, and
suspends, resumes or destroys it. The root package is the interface package. It
carries the contract types, the interfaces, the image allow-list decision,
the sentinels, the in-instance path constants and the audit event type names. It
registers no module of its own: it carries the factory a backend registers
through.

## What the root package holds

- **`Sandboxes`** is the lifecycle interface a caller takes up: sandboxes,
  commands, command input and output, and files: `WriteFile` takes a
  `WriteOptions` (the permission bits and whether to create missing parent
  directories), `ReadFile` reads and `RemoveFile` deletes. The `sandbox.manager`
  module delivers it; the tenant always comes from the context.
- **`Pinger`** is delivered exclusively by `sandbox.manager` beside
  `Sandboxes`. Its `Ping` asks the backend once, within the context and the
  `exec-timeout` setting, and answers nil or an error wrapping
  `ErrRuntimeUnavailable`; it reads no tenant and no stored state, does not
  retry, and logs a failure at Debug only.
- **`Runtime`** is the backend interface: `Ensure`, `Release`, `Remove`, `Exec`
  and `Observe` on a compute instance, and `Ping`, which asks the backend
  whether it takes calls now and touches no instance, with `Capabilities`, `Instance`,
  `ExecRequest` and `Observed`. `Ensure` returns an `EnsureResult`: the
  published ports and the instance's processor architecture in `GOARCH`
  spelling.
- **`CallHandler`** is what a business module implements to take the requests a
  process in a sandbox sends out. One handler takes one service name
  (`Service`) and answers a request in `HandleCall`; `sandbox.manager` collects
  every handler at assembly. A sandbox declares `Declaration.Calls` to send
  requests, and `Sandbox.Calls` and `Sandbox.Arch` report the declaration and
  the architecture.
- **The contract types** (`Declaration`, `Sandbox`, `Command`, `CommandSpec`,
  `Limits`, `Mount`, `Port`, `OutputReader` and the rest) and their value
  constants live in `sandbox.go`. `CommandQuery.IdempotencyKey` narrows
  `Commands` to the one command of the sandbox that holds the key: an empty
  list when none does, never `ErrCommandNotFound`, and the query starts no
  command. `CommandSpec.NoTimeout` runs a command with no time limit whatever
  `command-timeout` says, without reading that setting; it cannot be combined
  with a non-zero `Timeout`, and under one idempotency key a run that declares
  it and one that gives no timeout are different commands.
- **The image allow-list decision** lives in `images.go`: `NormalizeImage`
  completes a reference, `ParseImagePolicy` parses an allow-list into an
  `ImagePolicy` and `ImagePolicy.Allows` decides a reference. They are the
  rules `sandbox.manager` holds a declared image to, so a caller that decides
  with the deployment's list before `Create` gets the same answer. A malformed
  list names every malformed entry at once; the zero `ImagePolicy` allows
  nothing.
- **The sentinels** live in `errors.go`. Callers match them with `errors.Is`.
  Every `ErrMountNotAllowed` a `Sandboxes` method answers is inside a
  `MountNotAllowedError`, found with `errors.As`: its `Source`, `SubPath` and
  `Target` are the refused mount as declared, a refusal of the source alone
  sets `Source` only, and one the backend cannot tie to a mount leaves all
  three empty. A backend sets them as far as it can tell the mount.
- **The path constants** `RecordDir`, `SupervisorDir`, `GenerationPath`,
  `CallPath`, `ScratchDir` and `LinkDir` and the function `SupervisorPath` live
  in `paths.go`. `SupervisorPath` only concatenates the digest of one supervisor
  program into its path. `CallPath` is the program a process in the sandbox runs
  to send a request out, `ScratchDir` is the directory the sandbox's run
  identity owns for its own executable files, and `LinkDir` is where the links
  of `Declaration.Preparation` are made.
- **`Spec` and `NewModule`** in `module.go` are the factory a backend module is
  built with. A backend subpackage fills a `Spec` (module name, configuration
  namespace and prototype, items, stance, secrets, `Open`) and registers what
  `NewModule` returns; the module delivers `Runtime` exclusively and takes
  `log.Logger` as an optional dependency. `New` registers the secrets as
  redaction rules before it calls `Open`.
- **The audit event type names** `EventSandboxCreated` and
  `EventSandboxDestroyed` live in `events.go`. The capability does not publish
  them; the host does.
- **The state event type names** `EventStateSuspended`, `EventStateResumed` and
  `EventStateDestroyed` and their payload `StateChanged` live in `events.go`
  too. `sandbox.manager` publishes these, only when the assembly has a
  transactional outbox. A subscriber decodes the payload with
  `event.DecodePayload`; the tenant is `event.Event.TenantID`, and `Reason` is
  set only in a suspended event.

The capability mounts no HTTP route, exports no MCP tool and declares no
permission point.

`sandbox.manager` lives in `pkg/sandbox/manager` and has an `AGENTS.md` of its
own. The Docker backend lives in `pkg/sandbox/docker` and has an `AGENTS.md` of
its own. For the supervisor program, read `pkg/sandbox/supervisor/AGENTS.md`.

## Boundaries

- **The root package imports from this repository only `pkg/core`,
  `pkg/config`, `pkg/internal/literal` and `pkg/log`**, and its dependency
  closure stays within those packages' own closures. It imports no container
  client (`github.com/moby/`) and nothing from `pkg/db`, `pkg/tenant`,
  `pkg/http` or `pkg/authz`; a backend binds its client in the subpackage that
  deploys on it. `deps_test.go` holds this.
- **A backend registers through `NewModule`**, not through a module of its own
  making, so every backend delivers `Runtime` the same way and two backends
  enabled at once fail the startup.
- **The types, the interfaces, the image allow-list decision, the sentinels
  and the constants are the contract with a caller and a backend.** Adding a
  method, changing a signature or renaming a field is incompatible for every
  implementation and caller.

## Running it

On this capability alone:

```
go -C pkg build ./sandbox/...
go -C pkg test ./sandbox/... -run '<TestName>'
env -C pkg golangci-lint run ./sandbox/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.

The journey tests live in `internal/e2e`. The directory holds only
`integration`-tagged test files, so an untagged build or test finds no package
there. The cases assemble `sandbox.manager` and `sandbox.docker` with the real
supervisor on the Docker daemon `DOCKER_HOST` names (the local unix socket when
it is unset), and each runs once on SQLite and once on the PostgreSQL that
`make deps-up` brings up from `compose.yaml`. A daemon or database that cannot
be reached fails the case; no case is ever skipped. Each registry's log is read
back when it closes or fails to start. A line that is not a JSON record with a
level fails the case, as does a record at WARN or above that the case does not
list in the bed's `ExpectedLogs`, and so does a listed entry not marked
`Optional` that no record matches. Each case takes its own
deployment name from `dockertest.Deployment`, and the containers, volumes and
networks carrying that name's label are removed when the case ends. Run them by
name from the repository root, with the backends' environment exported:

```
make deps-up
backend_env="$(python3 tools/backends.py env --state .cache/test-backends.env)" && set -a && eval "$backend_env" && set +a
go -C pkg test -count=1 -timeout=60m -tags=integration ./sandbox/internal/e2e/ -run '^TestJourneyLongRunningWork$'
make deps-down
```
