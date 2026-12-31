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
| `serve [args]` | The signing entry point. It stays resident, listens on the socket the `.conf` names, and answers a failed request with `SSH_AGENT_FAILURE` without exiting. |
| anything else, including no argument | One credential fetch. It exits with the exit code the platform returns and writes the returned bytes to standard output. |

The dispatch is the function `run` in `main.go`: it takes the two mode
functions as arguments, and tests pass substitutes for them. `fetchMain` and
`serveMain` each take a context, the arguments and an `invocation` (the `.conf`
path and the standard streams), and return the exit code. Tests call them
directly with substitute streams.

| Exit code | Meaning |
|---|---|
| 0, or the code the platform returns | The fetch finished; the code is the one the convention for that credential gives, including "no credential". |
| 1 | Any other failure; standard error says why. |
| 75 | The platform could not be reached within the `.conf`'s retry window; standard error says so. |

Both modes are placeholders at this point: each writes one line to standard
error and exits 1.

## Structure

| File | What it holds |
|---|---|
| `main.go` | `main`, the `.conf` path, the `invocation` and `handler` types, and `run`, which dispatches on the first argument. |
| `stub_fetch.go`, `stub_serve.go` | The two modes. |
| `channel.go` | The channel round trip and the retry on an unreachable channel, shared by the two modes: `exchange` sends one request through a `call` or `unix` channel and reads the reply, and `retryUnreachable` repeats an attempt while the failure wraps `errUnreachable`. |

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

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.
