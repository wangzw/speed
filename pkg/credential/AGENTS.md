# pkg/credential

The third-party credential capability: a caller stores a credential for a
tenant or a user, holds it on behalf of a user of it, reads its value or its
directory, and walks an owner through an authorization. The root package is the
interface package. It carries the contract types, the interfaces, the kind
extension types, the event constants and payloads, and the sentinels. It
registers no module of its own.

## What the root package holds

- **`Credentials`** is the management interface: create, replace, update,
  disable, enable, get, list, holders, delete and the list of kinds. The
  `credential.manager` module delivers it; the tenant always comes from the
  context.
- **`Uses`** is the interface a consumer takes up to hold a credential for a
  user of it and read what it yields: values, snapshots, directories, change
  sequences and signing keys. **`Listener`** is the callback a consumer delivers
  to be told at once when a holder's credentials changed.
- **`Authorizer`** is the interface for the user authorization flows: begin,
  complete, poll, session, cancel and the provider list.
- **`Runner`** with `RunSpec` is the interface a carrier delivers to run a
  tool against a directory credential.
- **The contract types** (`Spec`, `Credential`, `Holder`, `Use`, `Value`,
  `Snapshot`, `DirRef`, `AuthSession` and the rest) and their value constants
  live in `credential.go`, `uses.go` and `authorizer.go`.
- **The kind types** live in `kind.go`: the resource type `Kind` with `Support`,
  `Renewer`, `Renewed`, `Signer`, `DirKind`, `Dir` and `DirState`. A module
  declares a kind as a `core.Resource[credential.Kind]`; the
  `credential.manager` module consumes them.
- **The event constants and payloads** live in `events.go`. A payload is decoded
  with `event.DecodePayload`; the tenant is in the envelope.
- **The sentinels** live in `errors.go`. Callers match them with `errors.Is`.

The capability registers no module here: the module that delivers the
interfaces lives in a subpackage.

`credential.manager` lives in `pkg/credential/manager` and has an `AGENTS.md`
of its own. The design is `docs/design/modules/credential/design-credential.md`.

## Boundaries

- **The root package imports from this repository only `pkg/core` and
  `pkg/log`**, and its dependency closure stays within those packages' own
  closures. It imports nothing from `pkg/db`, `pkg/tenant`, `pkg/sandbox` or
  `pkg/http`. `deps_test.go` holds this.
- **The interfaces, the types, the constants, the event payloads and the
  sentinels are the contract with callers and kind implementations.** The method
  set of an interface, the fields of a type and the value of a constant are
  fixed once published: adding a method breaks every implementation, and
  changing a signature or renaming a field breaks every caller.

## Running it

On this capability alone:

```
go -C pkg build ./credential/...
go -C pkg test ./credential/... -run '<TestName>'
env -C pkg golangci-lint run ./credential/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.

The journey tests live in `internal/e2e/local`. The directory holds only
`integration`-tagged test files, so an untagged build or test finds no package
there. The cases assemble `credential.manager`, `credential.delivery` and
`credential.local` with the database, log, tenant catalog, in-memory event bus,
outbox relay and settings modules, supply a `clocktest` manual clock as the
`clock` module's instance so that they move time forward instead of waiting,
and call the capability's interfaces directly, never over HTTP. The OAuth
provider comes from `internal/oauthtest` and the code hosting service from
`internal/gittest`. They need git on `PATH`, `git http-backend` included, and
the Go toolchain: the first case that needs the helper program builds it for
the host with `go build`. Each case runs once on SQLite and once on the
PostgreSQL that `make deps-up` brings up from `compose.yaml`. A database that
cannot be reached fails the case; no case is ever skipped. Each registry's log
is read back when it closes or fails to start. A line that is not a JSON record
with a level fails the case, as does a record at WARN or above that the case
does not list in the bed's `ExpectedLogs`, and so does a listed entry not
marked `Optional` that no record matches. `credential.local`'s
`socket-dir` is made directly under `TMPDIR`, and a case fails, naming the
length of `TMPDIR`, when a socket path there would exceed the platform's limit;
inside a worktree set `TMPDIR` to a short directory, for example
`<repository root>/.workflow/tmp/cj`, created beforehand. Run them by name from
the repository root, with the backends' environment exported:

```
make deps-up
backend_env="$(python3 tools/backends.py env --state .cache/test-backends.env)" && set -a && eval "$backend_env" && set +a
TMPDIR=<short directory> go -C pkg test -count=1 -timeout=60m -tags=integration ./credential/internal/e2e/local/ -run '^TestLocalRunClone$'
make deps-down
```

The sandbox journey tests live in `internal/e2e/sandboxed`. The directory too
holds only `integration`-tagged test files. The cases assemble
`credential.manager`, `credential.delivery` and `credential.sandbox` with
`sandbox.manager`, `sandbox.docker` and the real supervisor on the Docker
daemon `DOCKER_HOST` names (the local unix socket when it is unset), and call
the capability's interfaces directly, never over HTTP. Each case runs once on
SQLite and once on the PostgreSQL that `make deps-up` brings up from
`compose.yaml`. A daemon or database that cannot be reached fails the case; no
case is ever skipped. The sandboxes run as the test process's uid and gid, so a
process running as root fails the cases. Each case takes its own deployment
name from `dockertest.Deployment` and builds its test image with
`dockertest.BuildImage`; when the case ends, the containers, volumes and
networks carrying the deployment's label are removed, and the image after them
by its tag. The git and SSH services the sandboxes reach listen on the gateway
address of the case's sandbox network, the only host listener a container
reaches, so run the cases in the host's network namespace: a namespace holding
only loopback cannot bind that address. Run them by name from the repository
root, with the backends' environment exported:

```
make deps-up
backend_env="$(python3 tools/backends.py env --state .cache/test-backends.env)" && set -a && eval "$backend_env" && set +a
go -C pkg test -count=1 -timeout=60m -tags=integration ./credential/internal/e2e/sandboxed/ -run '^TestAuthorizedRepositoryWork$'
make deps-down
```
