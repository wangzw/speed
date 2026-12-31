# pkg/credential/sandbox

The sandbox carrier of credential delivery: it puts credentials into agent
sandboxes, answers the helper programs that run inside them, and runs
directory-shaped credential tools in temporary sandboxes. Read
`pkg/credential/delivery/AGENTS.md` for the `delivery.Carrier` contract it
implements, `pkg/sandbox/AGENTS.md` for the sandbox capability it uses, and
`docs/design/modules/credential/design-credential-delivery.md` for the design
(the sandbox carrier section).

## What the package delivers

- **The module `credential.sandbox`** (`sandbox.ModuleName`). `Module()` is its
  descriptor, and an `init` function registers it in `core.ProcessRegistry`, so
  importing the package is what registers it. It requires `sandbox.Sandboxes`,
  `delivery.Deliveries`, `delivery.Helpers` and `tenant.Catalog`; the clock, the
  logger and the event bus are optional. It delivers `delivery.Carrier` and
  `sandbox.CallHandler`, neither exclusive, and `credential.Runner`
  exclusively. It has no `Start`, `Migrate` or `Close`, and no tables.
- **The carrier of kind `sandbox`.** The exported constant `sandbox.Kind` is
  the `Kind` of the `delivery.Environment` that names a sandbox; its `ID` is
  the sandbox ID. All thirteen methods of `delivery.Carrier` are implemented:
  - `Stat` reads the sandbox with `Get`. `Running` is the state being
    `running`, `Arch` is `Sandbox.Arch`, `Helper` is `Sandbox.Calls`, and
    `Root` is empty. A sandbox that is not running is answered like any other.
  - `WriteFile` calls the sandbox's `WriteFile` with the mode as given and
    `Parents` set, so the missing parent directories are made. `RemoveFile`
    calls the sandbox's `RemoveFile`, for which a missing path is a success.
  - `DeclareDir` needs no sandbox. It answers a `sandbox.Mount` value, which
    the caller adds to the mounts the sandbox is created with: `Source` is the
    configured mount source, `SubPath` is `<tenant>/<credential>`, `Target` is
    the target given, and the mount is read-write. The tenant in the context
    must be the tenant of the `DirRef`, and both parts of the sub-path must be
    single path elements; otherwise it answers an error and no mount.
  - `CheckDir` accepts a sandbox that has a read-write mount with the same
    `Source`, and the same `SubPath` and `Target` after `path.Clean`. A
    read-only mount, a different source, sub-path or target, or no configured
    mount source gives `delivery.ErrUnsupported`.
  - `PlaceDir`, `UnplaceDir`, `PlaceSocket` and `RemoveSocket` do nothing and
    answer nil: the mount is made when the sandbox is created, and the signing
    entry is reached through the call path. `SocketAddress` answers
    `HelperTarget.Socket` unchanged.
  - `HelperChannel` answers a `helperwire` channel of kind `call` with path
    `sandbox.CallPath` and service `credential`. It does not look at the
    sandbox.
- **The call handler for the service `credential`.** `HandleCall` decodes the
  helper's request with `helperwire.DecodeRequest` and calls
  `Helpers.Answer`. The environment is `{Kind: sandbox.Kind, ID: <sandbox ID>}`
  and the tenant is the one in the context, both given by the sandbox module;
  nothing in the request body chooses them. A request that does not decode, or
  an `Answer` that fails, is an error, so the helper exits with 1 and does not
  retry. An error never quotes the request, the reply or the tool's output.
  A repeated request costs one more `Answer` and changes nothing else.
- **The sandbox state events.** When the assembly has an event bus, `Init`
  subscribes to `sandbox.EventStateResumed` and `sandbox.EventStateDestroyed`
  under the subscriber name `credential.sandbox`; a suspended sandbox is not
  subscribed to.
  - A resumed sandbox is entered through `Catalog.Enter` and `Deliveries.Sync`
    is called. A tenant that is disabled or deleted is skipped with a debug
    line.
  - A destroyed sandbox is entered through `Catalog.EnterRegistered`, which
    also takes a disabled or deleted tenant, and `Deliveries.Forget` is called.
  - `delivery.ErrNotFound` from either call is a success, because most
    sandboxes have no plan. A payload that is not a `sandbox.StateChanged`, or
    has no sandbox ID, or an event without a tenant, is an error and the delivery
    layer is not called. Nothing is retried.
- **The runner.** `Run` makes a temporary sandbox in the tenant of the
  context, mounts the credential's directory read-write at `RunSpec.Target`,
  runs `Argv` in it, follows the output to its end and answers the exit code.
  `Sweep` destroys the temporary sandboxes a `Run` left behind. See below.

## Configuration

`credential.sandbox.mount-source` is the name of the mount source, in the
sandbox backend, that points at the `directory-root` of `credential.manager`.
It may be left unset. A value with leading or trailing white space, which
includes one made of white space alone, fails the start and names the key.
Whether the backend declares the source is decided by the backend when a
sandbox is created (`sandbox.ErrMountNotAllowed`); this package does not check
it.

Without a mount source, directory-shaped credentials cannot be delivered into a
sandbox: `DeclareDir` and `CheckDir` answer `delivery.ErrUnsupported` and `Run`
answers an error wrapping `credential.ErrUnsupported`.

## What a caller does

- **Declare calls at creation.** A plan with a helper item needs a sandbox
  created with `Calls: true`; `Stat` reports it as `Helper`. A plan with `Dirs`
  needs each `DirDeclaration.Declaration` (a `sandbox.Mount`) among the
  sandbox's mounts and the sandbox's run identity equal to `Plan.User`. Both
  can only be settled when the sandbox is created.
- **Put the helper under `sandbox.ScratchDir`.** Unless the image guarantees a
  directory that the run identity can write and execute from and that no other
  sandbox shares, take `HelperTarget.Path` and `HelperTarget.Socket` below
  `sandbox.ScratchDir`.
- **Call `Sync` after a resume.** Call it once after resuming a sandbox and
  before running a command in it. The event subscription does the same, but an
  event can be lost or repeated, and without an event bus there is no
  subscription at all.
- **Leave the cleanup after a destroy to the delivery layer.** With an event
  bus, the subscription of this package calls `Forget` for a destroyed
  sandbox. Without a bus, or when a destroy event is lost, the delivery state
  of a destroyed sandbox is cleaned up by the liveness check of
  `credential.delivery`: it asks `Stat` about each environment and passes one
  that answers `delivery.ErrGone` to `Forget`. This package does not do it, and
  the caller does not have to.
- **Start and stop `serve` around the delivery.** Start it after `Status` shows
  the helper item delivered, with no time limit. Cancel it before the sandbox is
  suspended, and after a resume call `Sync` before starting it again.
- **Give an image that knows the run identity when the tool is OpenSSH.** The
  image needs an `/etc/passwd` entry for the uid of the run identity, or ssh
  exits with `No user exists for uid <uid>`. This package does not write it.

When the module stops, `HandleCall` answers every request with a reply that
asks the helper to try later (`helperwire.Reply.Retry`), without decoding it or
calling `Answer`; the helper treats the channel as unreachable.

## Error classes

The carrier maps the sandbox sentinels to the delivery sentinels, and the
answer wraps both, so `errors.Is` finds either:

| Sandbox sentinel | Delivery sentinel |
|---|---|
| `sandbox.ErrStateConflict` | `delivery.ErrNotRunning` |
| `sandbox.ErrSandboxBusy`, `sandbox.ErrRuntimeUnavailable` | `delivery.ErrBusy` |
| `sandbox.ErrSandboxNotFound` | `delivery.ErrGone` |

Every other error, including `sandbox.ErrInvalidRequest`,
`sandbox.ErrSupervisorUnavailable` and `sandbox.ErrFileNotFound`, comes back
with the operation and the sandbox ID added and wraps no delivery sentinel. In
particular it is never `delivery.ErrGone`. Every carrier method that calls
`Sandboxes` goes through this mapping.

## The runner

- **The run.** `Run` first refuses, without creating a sandbox, a `Timeout`
  that is not positive, a user or group ID outside the `uint32` range, a
  missing mount source, a `DirRef` whose tenant is not the tenant of the
  context, and a `DirRef` whose parts are not single path elements. The
  temporary sandbox gets the image and run identity of the spec, one
  read-write mount (the mount source, the sub-path `<tenant>/<credential>`, the
  target of the spec), no calls, no isolation and the default limits. The
  command's `Env` goes to the command alone through `CommandSpec.Env`; it is
  not stored in the sandbox declaration.
- **The output.** It is followed to its end with the stream reopened at
  `OutputReader.Offset()` when it breaks with `sandbox.ErrRuntimeUnavailable`,
  and discarded. It is not logged, not put into an error and not kept. After
  five breaks in a row without a byte of progress `Run` gives up.
- **The result.** A command that exits answers its exit code, a non-zero one
  included. A command that ended by timeout, loss, out-of-memory, cancellation
  or destruction answers an error that names the way it ended and the sandbox,
  and carries no output.
- **The destruction.** Whatever the result, the temporary sandbox is destroyed
  with a context that keeps the values of the caller's context but not its
  cancellation, and a time limit of its own. `sandbox.ErrSandboxNotFound` counts
  as destroyed. Any other failure is logged as a warning with the sandbox ID
  and left to `Sweep`.
- **The labels.** A temporary sandbox carries `credential.sandbox.runner` with
  the value `1`, and `credential.sandbox.deadline`, the Unix time in
  milliseconds, in decimal, of the moment of creation plus the timeout plus a
  margin of five minutes. The two keys and the format are a persistent format:
  another replica reads them, and they do not change between versions.
- **The sweep.** `Sweep` lists the tenants and skips the deleted ones, whose
  sandboxes the sandbox capability destroys itself. It enters each other tenant
  through `Catalog.EnterRegistered`, which also takes a disabled tenant, and
  lists the sandboxes that carry the runner label, 200 at a time and following
  `After`. One whose deadline is earlier than now is destroyed. A deadline
  label that is missing or not a decimal number counts as passed and is logged
  as a warning. One whose deadline has not passed is left alone, because
  another replica may be using it. A failure in one tenant or one sandbox does
  not stop the rest; the failures are joined, each with the tenant and the
  sandbox, and answered at the end.
- **The limits.** The image must be on the sandbox backend's image allow list,
  and a temporary sandbox counts against the tenant's and the deployment's
  concurrency limits. When the sandbox capability refuses to create one, the
  sentinel (`sandbox.ErrQuotaExceeded`, `sandbox.ErrCapacityExceeded`,
  `sandbox.ErrImageNotAllowed`, `sandbox.ErrMountNotAllowed`) stays in the
  error chain of `Run`.

## Boundaries

- **This is the one package outside tests that imports both `pkg/credential`
  and `pkg/sandbox`.** Its dependency closure holds none of
  `pkg/credential/manager`, `pkg/credential/local`, `pkg/credential/admin`,
  `pkg/sandbox/manager`, `pkg/sandbox/docker`, `pkg/sandbox/supervisor`,
  `pkg/sandbox/internal` and the Docker client. `deps_test.go` holds this.
- **A request from a sandbox is untrusted input.** The environment and the
  tenant of a reply come from the sandbox ID and the context. No error, log
  line or test assertion holds a request's standard input, a reply's standard
  output, the value of a `RunSpec.Env` entry or a tool's output; an
  environment or a credential appears by its identifier.
- **The carrier holds no state of its own** beyond the stopping flag. Whether
  the sandbox has the delivered files is the sandbox's, and what has been
  delivered is the delivery layer's.

## Running the checks

From the repository root, for the files of this package:

```
go -C pkg test ./credential/sandbox/... -run '<TestName>'
env -C pkg golangci-lint run ./credential/sandbox/...
```

The unit tests use the doubles of `fakes_test.go` and connect to no sandbox
backend and no database. The package has no `integration` cases: delivery into
a real sandbox, the helper round trip, the events and the runner are checked
in the credential's sandbox journey.
