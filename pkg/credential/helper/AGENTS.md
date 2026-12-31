# pkg/credential/helper

The credential helper program: a single `main` package that tools in a
sandbox or on a host run to obtain a credential. It registers no module. It
imports only the standard library and
`pkg/credential/internal/helperwire`, and `deps_test.go` holds this. The
package carries no build constraint: the sandbox is Linux, but the host of a
local carrier may be darwin, and the package still compiles on Windows.

## How it runs

The program reads the `.conf` file beside its own executable (the path of
`os.Executable()` plus `.conf`). If it cannot find its own path it writes one
line to standard error and exits 1. The first argument picks the mode:

| Invocation | What it is |
|---|---|
| `serve` | The signing entry point. It takes no arguments, stays resident, listens on the socket the `.conf` names and forwards each agent message to the platform. A request it cannot get answered is answered with `SSH_AGENT_FAILURE`; that never ends the program. |
| anything else, including no argument | One credential fetch. It exits with the exit code the platform returns and writes the returned bytes to standard output. |

The dispatch is the function `run` in `main.go`: it takes the two mode
functions as arguments, and tests pass substitutes for them. `fetchMain` and
`serveMain` each take a context, the arguments and an `invocation` (the `.conf`
path and the standard streams), and return the exit code. Tests call them
directly with substitute streams.

| Exit code | Meaning |
|---|---|
| 0, or the code the platform returns | The fetch finished; the code is the one the convention for that credential gives, including "no credential". `serve` returns 0 only when its context ends; `main` passes a context that never ends, so a signal is what stops the program. |
| 1 | Any other failure; standard error says why. For `serve`: an argument after `serve`, a `.conf` that cannot be read, an empty `socket`, a `retry_for` that is not a duration, a socket it cannot create or a listener that cannot go on. |
| 75 | The platform could not be reached within the `.conf`'s retry window; standard error says so. |

Both modes are complete.

## The fetch mode

`fetchMain` in `fetch.go` sends one request through the channel the `.conf`
names and ends with what the platform answers. The request carries the plan
path from the `.conf`, the arguments, and the standard input.

- **Standard input.** It is read to its end before the first attempt, so a
  retry sends the same request, and more than `helperwire.MaxRequest` bytes is a
  failure. When the `.conf` sets `no_stdin` the program does not touch standard
  input and sends an empty one, so a tool that leaves a terminal or an open pipe
  there does not hold the program.
- **The `.conf` is read again before every retry.** The first attempt uses the
  file read at the start; each retry reads it anew and takes only its channel,
  because the address of a local carrier's socket changes when the platform
  restarts. The retry window is the `retry_for` of the first read. A `.conf`
  that cannot be read, is not valid, or has a `retry_for` that does not parse
  ends the call with 1 without a retry.
- **What counts as unreachable.** A `call` program that exits 69 or cannot be
  started, a `unix` socket that cannot be connected, and a reply with its retry
  mark set all wrap `errUnreachable` and are retried every second until
  `retry_for` has passed; `retry_for` of `0s` tries once. Any other failure
  of the channel, including any other exit of a `call` program, is not retried.
  The channel round trip and the retry are in `channel.go`; `fetchMain` only
  chooses what to do with their results.
- **Output.** The reply's standard output goes to standard output and its exit
  code is the program's. A failure, whether it exits 1 or 75, writes one line to
  standard error and nothing to standard output.

## Structure

| File | What it holds |
|---|---|
| `main.go` | `main`, the `.conf` path, the `invocation` and `handler` types, and `run`, which dispatches on the first argument. |
| `fetch.go` | The fetch mode: `fetchMain` reads the `.conf` and the standard input, and runs `fetchWith` with the pause and the round trip given. |
| `serve.go` | The `serve` mode: `serveMain`, the listener, the loop over connections and `serveForwarder`, which forwards one message. |
| `channel.go` | The channel round trip and the retry on an unreachable channel, shared by the two modes: `exchange` sends one request through a `call` or `unix` channel and reads the reply, and `retryUnreachable` repeats an attempt while the failure wraps `errUnreachable`. `defaultRetryPause`, one second, is the wait between two attempts. |

## serve

`serve` reads the `.conf` once at start; a change to the file takes effect on
the next start. `retry_for` is parsed with `time.ParseDuration` and is how long
one message is retried while the channel is unreachable; `0s` tries once.

- **The socket.** `serveListen` creates the missing parent directories of
  `socket` with mode `0700` and listens on a temporary name in the same
  directory, a dot and six random lower-case letters or digits
  (`serveTempName`), then renames it to `socket`, which replaces whatever file
  was there. The temporary path therefore exceeds the final one by at most six
  bytes. The longest `socket` the plan may carry is 100 bytes, so the
  temporary path stays within 106, inside the 107 a Linux unix socket path
  allows; `serve` does not check the length itself. A temporary name that is
  taken is replaced by another, up to `serveTempTries` times. After the rename
  `SetUnlinkOnClose(false)` is set, and `serve` removes no name when it ends:
  the file it leaves behind is replaced by the next start's rename.
- **Connections.** Each connection has its own goroutine and its messages are
  answered in order. A message of length zero is answered with
  `SSH_AGENT_FAILURE` on the spot and the connection stays open. A message over
  `helperwire.MaxAgentMessage` is answered with `SSH_AGENT_FAILURE` and the
  connection is closed, since its body was not read and the next frame cannot be
  found.
- **session-bind.** `session-bind@openssh.com` is forwarded like every other
  message, so the platform answers it in one place. `serve` also keeps the host
  key it carries (`helperwire.ParseSessionBind`) for the rest of that
  connection and sends it as `Request.HostKey` with that message and every
  later one; the last one wins, and another connection never sees it.
- **Forwarding.** `serveForwarder.forward` sends the message through
  `retryUnreachable` and `exchange`. After the retry window, or on a failure
  that is not an unreachable channel, only that message gets
  `SSH_AGENT_FAILURE`; so does a reply with a non-zero exit code or with empty
  or overlong standard output. The next message is tried afresh.
- **What it writes.** Standard error gets the reason `serve` could not start or
  could not go on listening, and nothing about a single request: the log holds
  no request or reply.

A path that is too long for a unix socket does not announce itself to the tool
that uses it: `ssh-add` reports `No such file or directory`, which does not
point at the length.

`serveWith` is `serveMain` with the pause between attempts given; the cases
pass `serveTestPause`, one millisecond, so a retry costs no time. The platform
behind the channel is a unix socket the case listens on itself:
`serveChannelAt` answers each connection's request with a function of the
request's position and the request, and `serveChannel.got` returns the requests
received. A case needs a short directory for its sockets, so `serveTestDir`
creates one named `sv` plus a random suffix directly under `TMPDIR`, and
`serveCheckSocketLen` fails the case, naming the length of `TMPDIR`, when a
socket path in it passes 100 bytes. Run these cases with a short `TMPDIR`.

`TestServeInteropWithAgentClient` connects `golang.org/x/crypto/ssh/agent`'s
client to `serve` with an `agent.NewKeyring` behind the channel. The package
imports only the standard library and `helperwire`, which `deps_test.go`
checks with `go list -deps`, so the test files may import `x/crypto` and the
program still does not.

## Building it

The deployer builds one copy per architecture from the same module version as
the business program, and gives the paths to `credential.delivery.helper`.
Turn cgo off and take `GOOS` from the system of the environment the program
runs in:

```
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go -C pkg build -o helper-amd64 ./credential/helper
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go -C pkg build -o helper-arm64 ./credential/helper
```

From a module that depends on this one, name the package by its import path:

```
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o helper-amd64 github.com/vislake/speed/pkg/credential/helper
```

## Running it

On this package alone:

```
go -C pkg test ./credential/helper/ -run '<TestName>'
GOOS=windows GOARCH=amd64 go -C pkg vet ./credential/helper/
GOOS=darwin GOARCH=arm64 go -C pkg vet ./credential/helper/
env -C pkg golangci-lint run ./credential/...
```

The cases that listen on a unix socket (`channel_test.go`, `fetch_test.go`) make
a directory with a short name under `TMPDIR`, because a unix socket path holds
107 bytes on Linux and 103 on darwin and a deep `TMPDIR` overflows it. A path
over the limit fails the case, and the message gives the path's length and
`TMPDIR`'s. Point `TMPDIR` at a short directory for such a run:

```
TMPDIR=<short directory> go -C pkg test ./credential/helper/ -run '<TestName>'
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.
