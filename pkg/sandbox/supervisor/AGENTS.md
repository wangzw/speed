# sandbox/supervisor

`supervisor` is a `package main` program, not a library. A deployer builds it
and `sandbox.manager` places it inside each sandbox, where it starts, feeds,
observes and cancels the commands the sandbox runs. The manager calls it once
per operation through `Runtime.Exec`, and a backend runs `idle` as the compute
instance's main process. The design is
`docs/design/modules/design-sandbox.md`, "Supervising a command" (lines
750-766) for the subcommands, and line 476 for the fact that the calling
convention is internal, with `idle` as the one exception. This file states only
what a change inside the package has to respect.

## Boundaries

- Every source file builds on Linux only (`//go:build linux`), so the program
  is never compiled for another platform (design line 496).
- The package imports the standard library, `golang.org/x/sys/unix` and
  `pkg/sandbox/internal/wire`, and nothing else. `deps_test.go` checks it.
- `sandbox.manager` imports `wire` on every platform, so `wire` stays free of
  Linux-only code outside its `*_linux.go` files. Linux-specific code that the
  supervisor alone uses belongs in `*_linux.go` files here or in `wire`.
- The program is statically linked and runs in an image with no shell or C
  library (design line 409), so it must not call out to external programs.

## The wire package

`pkg/sandbox/internal/wire` is not a capability directory and not a shared unit
under `pkg/internal/`, so it has no `AGENTS.md` of its own; this section covers
it. It holds the calling convention both sides compile against: the invocation
arguments and subcommands, the frames exchanged over standard input and
output, the request and response headers, the record directory's paths and file
formats, the `ctl` socket messages and two Linux helpers. `calls.go` holds what
outbound calls need: the service name rule (`ValidService`), the result codes
(`CallCode`), the `serve-calls` request and reply frame payloads
(`CallRequest`, `CallReply`, `CallFrameLimit`) and the messages on the `calls`
socket (`WriteSocketRequest`, `WriteSocketReply` and their readers). It imports
no other package of this module, so the manager and the supervisor never depend
on each other. A change to it is a change to both sides.

## Compatibility of the record directory

The supervisor that created a compute instance can be older than the one the
manager now ships, and a supervisor process of an older version may still be
watching a running command. Two groups of formats follow from that.

- The layout and formats listed at design line 768 never change: the command
  directory's location and name, the names of `boot`, `claim` and `status` and
  what their presence means, the content of `boot`, and the content of a
  `status` whose reason is `lost`. The format of `workdir` never changes
  either. Neither do the names of the `stdout` and `stderr` stream directories
  or the segment name format inside them, an offset as a zero-padded decimal
  of 19 digits.
- The socket `calls` directly under the record directory, and the messages that
  cross it (`WriteSocketRequest` and `WriteSocketReply` in `wire`), never
  change. `call` and `serve-calls` can come from different versions of the
  supervisor, so the two ends of that socket must understand each other whatever
  the versions. The frames `serve-calls` exchanges with the manager follow the
  calling convention's `wire.Version` instead.
- Every other format, and the `ctl` protocol, must stay compatible with each
  version still in use, so that commands an older supervisor started can still
  be queried, read, written and cancelled.

## The call program

`call` is not a subcommand and is not in the table `register` fills. `main`
looks at the last element of `os.Args[0]` first: when it is the last element of
`wire.CallPath`, the program runs `callMain` with the arguments after its name;
for any other name it runs `dispatch`. A process in the sandbox runs it as
`call <service>`, with the request on standard input and the answer on
standard output. It takes no version number, so `[wire.Version, "call"]` given
to `dispatch` is an unknown subcommand. Its exit code is the contract with the
process that runs it:

| Exit code | Meaning |
|---|---|
| 0 | the answer was written to standard output |
| 1 | the handler answered with an error, timed out, or the request or the answer was over the call limit; the cause is on standard error |
| 68 | no handler takes the service name |
| 69 | nothing takes the request |

## Writing and removing files

`write-file` and `remove-file` act as the sandbox's run identity, the process
itself, and never name the path or the content on standard error.

- **`write-file` mode.** A request `Mode` of zero keeps the default: the new
  file is created with `0644` under the process's umask. A non-zero `Mode`
  gives the file exactly those bits, set on the temporary file's descriptor
  as soon as it is created, before any data is read, so the content never
  sits under wider bits; the umask does not reduce them. An existing file is
  replaced by the new one and does not keep its old mode; a symbolic link
  target is replaced itself.
- **`write-file` path.** Whatever `Parents` says, a path that is not in its
  cleaned form (a trailing slash, a `.` or `..` element, a repeated slash)
  answers `invalid` before the file system is looked at, no temporary file is
  created and no data frame is read: the temporary file is created in the
  directory the path names lexically, while the rename resolves the path as
  given, and a `..` after a symbolic link puts the two in different
  directories. That refusal, like the others that need no look at the file
  system (a relative path, a size over the limit), comes first.
- **`write-file` parents.** With `Parents`, the missing directories on the path
  are created from the top down before any data is read, each with `0700`
  regardless of the umask and owned by the run identity. A level that exists
  as a directory is left as it is. A level that is a symbolic link, whatever
  it points at, or any other non-directory answers `not-directory`, and
  nothing below it is created. The levels already created stay when a later
  step fails, the data phase included. Without `Parents` a missing level, or
  one that is not a directory, answers `not-found`.
- **Names the file system refuses as too long.** When a system call of
  `read-file`, `write-file` or `remove-file` fails with `ENAMETOOLONG` (the
  whole path is over `PATH_MAX`, or one element is over `NAME_MAX`), the
  answer is `invalid` with exit code 0, and standard error does not carry the
  path. `write-file` answers it at whichever step meets it (the target's
  `Lstat`, the temporary file, the rename, a level created for `Parents`) and
  removes the temporary file as on any failure; the levels created before
  that step stay, as in the item above.
- **`remove-file` request.** It reads the header frame and the end frame
  before it touches anything; a request cut short removes nothing and exits
  with 1.
- **`remove-file` behaviour.** A path that is not absolute, or not in its
  cleaned form (see `write-file` path), answers `invalid` before the file
  system is looked at. A path that does not exist, or whose parent does not exist or is not a
  directory, answers `ok`, so the call is idempotent. A directory, empty or
  not, is never removed and answers `is-directory`. Anything else is unlinked
  itself and never followed, a symbolic link included, and a dangling one
  too. An `unlink` that fails with `EACCES`, `EPERM` or `EROFS` answers
  `permission`, and `EBUSY`, which a file that is a mount's `Target` gives,
  answers `mount-target`.

## Adding a subcommand

One subcommand is one file. The file defines the handler and registers it from
`init` with `register`, naming a `wire.Sub...` constant. `register` panics on
a name outside the twelve subcommands or on a second registration. Tests never
register in the real global table: a check of `registered` swaps in a
stand-in table and restores the real one on cleanup. To check a real
registration, use `registered(sub)`.

`dispatch` answers three exit codes itself, written to standard error without
the command ID or any request content:

| Exit code | Cause |
|---|---|
| 64 | the first argument is not `wire.Version` |
| 65 | the subcommand is unknown or has no handler |
| 66 | the arguments do not fit the subcommand |

All three stay below 126 and 128, which a command's own exit code and a death
by signal may use (see `dispatch.go`). A handler returns the program's exit
code, and the codes the manager reads are the contract in `wire`.

## Building it

The deployer builds one copy per architecture from the same module version as
the business program, and gives each path to `sandbox.manager` under
`supervisor`, keyed by `GOARCH` (design lines 427 and 464):

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go -C pkg build -o supervisor-amd64 ./sandbox/supervisor
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go -C pkg build -o supervisor-arm64 ./sandbox/supervisor
```

From a module that depends on this one, name the package by its import path:

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o supervisor-amd64 github.com/vislake/speed/pkg/sandbox/supervisor
```

The manager names the program's path inside a sandbox by the digest of the
file's content, so the path is not configured.

## Running it

From the repository root, over every module in the workspace:

```sh
make build
make test
make test-race
make lint
make check
```

CI runs the segments of `make check` as parallel jobs. On this package and its
`wire` dependency alone:

```sh
go -C pkg build ./sandbox/...
go -C pkg test ./sandbox/supervisor/... ./sandbox/internal/wire/...
go -C pkg test -race ./sandbox/supervisor/... ./sandbox/internal/wire/...
env -C pkg golangci-lint run ./sandbox/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.
