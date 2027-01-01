# pkg/credential/local

The carrier for tools that run directly on the platform's host. An environment
is a root directory the caller prepares; the module `credential.local` delivers
a `delivery.Carrier` of kind `local` and the `Locals` that open and close such
environments. The design is
`docs/design/modules/credential/design-credential-delivery.md`; this file
records what a contributor to the package needs and does not restate it.

## Module and configuration

- **Module `credential.local`.** It requires `db.Database`, `tenant.Catalog`,
  `delivery.Deliveries` and `delivery.Helpers`, and takes `clock.Clock` and
  `log.Logger` when they are there. It delivers `delivery.Carrier` and
  `quiesce.Quiescer` non-exclusively and `Locals` exclusively. It declares no
  settings and no locales. Its resources are the configuration schema and the
  migrations.
- **`host`** identifies this replica in the environment records. Empty means
  `os.Hostname()`, and a host name that cannot be read fails `Prepare`.
  Replicas on one machine each set their own `host`, or they take each other's
  environments for their own.
- **`socket-dir`** is optional. When set it is an absolute path, and the cleaned
  path plus `/` plus 32 characters must fit the platform's socket path limit
  (107 bytes on Linux, 103 on macOS); the 32 is the length of a signing
  socket's temporary name. A longer one fails `Prepare` and names the key, the
  length and the limit. `Start` creates a missing last level with mode `0700`
  (its parent must exist) and requires an existing one to be a directory, not a
  symbolic link, owned by the process's uid, with no group or other permission
  bit; otherwise the start fails and the permissions are left alone. The
  directory is what keeps other uids away from the sockets, whose own mode
  follows the umask. Windows does not check it. Without `socket-dir`, an
  environment has no helper socket (`CarrierInfo.Helper` is false),
  `HelperChannel`, `SocketAddress` and `PlaceSocket` answer
  `delivery.ErrUnsupported`, and `RemoveSocket` succeeds.
- **`stale-after`** is a duration, default zero, which never closes an
  environment on the caller's behalf; a negative value fails `Prepare`.
- **Windows.** `Open` answers an error wrapping `delivery.ErrUnsupported`. The
  Windows files are type-checked by a `GOOS=windows` vet and never run, and
  `lifecycle_windows_test.go` only has to compile.

## Environments

- **One row per environment** in `credential_local_environments`, primary key
  `(tenant_id, id)`, columns `root` (the root as resolved when it was opened),
  `host` and `opened_at` (epoch milliseconds from the module's `clock.Clock`,
  never the database clock), and an index on `(host, opened_at)`. The row is
  written with `clause.OnConflict`, the same statement on both dialects.
  Migrations live in `migrations/sqlite` and `migrations/postgres`.
- **The process holds an environment in memory** as open or closing: the
  resolved root, a `nofollow.Root` handle on it and the helper socket's path.
  The table is guarded by one mutex that is never held across a call into the
  delivery layer or a blocking file or network operation.
- **`Stat`** reads the row. No row answers `delivery.ErrGone`. A row this
  process holds open, not closing, whose `host` is this replica's answers
  running, with `Arch` set to `runtime.GOARCH` and `Root` the held root. Every
  other row answers not running, with the row's `Root` and an empty `Arch`: that
  covers an environment another replica took over, whose stale state here is
  dropped by the next `Close`. A failed read wraps its cause and never answers
  `ErrGone`.
- **Tenant.** Every method takes the tenant from `tenant.FromContext`. Without
  one it answers an error that wraps no delivery sentinel; `ErrGone` there
  would make the delivery layer forget the plan. Reads and writes stay inside
  the tenant; only the stale scan crosses tenants, with `tenant.CrossTenant`.
- **No secret or message content** appears in an error, a log line or a test
  assertion; environments appear by id.

## Writing into an environment

- **Everything goes through `nofollow`.** `WriteFile`, `RemoveFile`, `PlaceDir`
  and `UnplaceDir` take an absolute path in the environment, clean it lexically
  with `path.Clean` and hand the part below the root to the `nofollow.Root`.
  A relative path or the root itself fails with an error wrapping
  `fs.ErrInvalid`. A symbolic link on any level of a write fails with an error
  wrapping `nofollow.ErrSymlink`, which wraps no delivery sentinel, and
  nothing outside the root changes.
- **Missing parents** are created with mode `0700`; the tools run as the same
  uid.
- **`RemoveFile` and `UnplaceDir` treat what they cannot reach as already
  gone.** A missing path, a missing or non-directory parent, a symbolic link on
  a middle level and a root that no longer exists all succeed. This module never
  writes through a link, so nothing it wrote can be behind one, and an error
  would keep `Withdraw` and `Close` from finishing.
- **`PlaceDir`** makes `<root><target>` a symbolic link to `ref.Path`, which
  must be absolute. A link that already holds that path is left alone, a link
  that holds another path is replaced, and a directory or file there is an error
  and stays. `UnplaceDir` removes a symbolic link and nothing else, never what
  it points to.
- **Which state allows it.** An environment this process holds, open or
  closing, takes writes and removals. Otherwise a row answers
  `delivery.ErrNotRunning` and no row answers `delivery.ErrGone`. A closing
  environment whose root is gone answers writes `ErrNotRunning`, and removals
  succeed. These methods do not take the lifecycle lock below.

## Open and Close

- **The lock.** `Open`, `Close` and the stale close of one environment, keyed by
  tenant and id, exclude each other within the process. A later call waits for
  the earlier one; if its `ctx` ends first it answers an error wrapping the
  context's error. `Open` holds the lock while it calls `Deliveries.Sync`, and
  `Close` while it calls `Withdraw`, `Status` and `Forget`. The delivery layer
  calls back into the write and socket methods from those calls, so no method
  other than `Open`, `Close` and the stale close may take the lock, and none
  that does may be called from the delivery layer.
- **`Open`** checks that the id is not empty and that `Root` is absolute,
  resolves it once with `filepath.EvalSymlinks`, and requires the result to be
  a directory owned by the process's uid. Then, under the lock: open a handle
  on the resolved root, create the helper socket when `socket-dir` is set,
  write the row (resolved root, this replica's `host`, now), record the
  environment as open in memory, and call `Sync` and wait for it. A failure in
  the first three closes what was opened and leaves the memory as it was. When
  `Sync` fails, `Open` answers an error wrapping it, the environment stays open
  and another `Open` runs `Sync` again. Opening an environment already held
  updates the row's `opened_at` and `host`, keeps the helper socket, keeps the
  handle when the resolved root is the same, and otherwise switches to a handle
  on the new root and closes the old one, leaving files under the old root
  alone. A row of another host is rewritten to this one.
- **`Close`** reads the row. No row succeeds without calling the delivery
  layer, after dropping any state this process still holds. A row of another
  host answers an error wrapping `ErrElsewhere`, also after dropping that
  state. Otherwise it enters the tenant with `tenant.Catalog.EnterRegistered`,
  so a disabled or deleted tenant closes as usual, and marks the environment
  closing, in which `Stat` answers not running and writes and removals keep
  working. If the process does not hold it, a handle is opened on the row's
  root, or none when the root no longer exists. The steps are `Withdraw`;
  `Status`, with `UnplaceDir` on every `DirStatus.Mount.Target` (an error
  wrapping `delivery.ErrNotFound` means no directories); removal of the helper
  socket; `Forget`; deletion of the row; and last the memory and the handle.
  A step that fails answers an error wrapping its cause and restores the memory
  as it was before the call, the removed helper socket excepted; calling `Close`
  again carries on, because every step is safe to repeat.
- **Stop framework.** `Stop` sets a stop mark, closes the registered listeners,
  waits for the connections being served within its `ctx`, cancels the context
  the answers on the sockets run under, and removes the registered files. It
  can be called again, and before `Start`. On `ctx` expiry it closes the
  remaining connections and answers the context's error. Once it has begun,
  placing a signing socket or creating a helper socket answers an error that
  wraps no delivery sentinel.

## The helper socket

One unix socket per open environment, in `socket-dir`, named by 8 random bytes
in hexadecimal plus `.sock` (21 characters). That is never a signing socket's
24-character name, and the name is drawn again, up to four times, when it is
taken. A path over the limit fails.

- One connection carries one request and one reply (`helperwire`), with a
  30-second read and a 30-second write deadline.
- The tenant and the environment id belong to the socket, never to the request.
  The answer runs through `Helpers.Answer` with `Kind` `local` after
  `EnterRegistered` on the socket's tenant, under the context the stop cancels.
  The request's `Path`, `Args`, `Stdin` and `HostKey` reach `Answer` as they
  came, and its `Stdout` and `ExitCode` make the reply.
- While the carrier is stopping the reply is `Reply{Retry: true}`, which the
  helper program takes as the channel being down. An `Answer` error during the
  stop gives the same reply. Any other `Answer` error, a request that does not
  decode and a tenant that cannot be entered close the connection without a
  reply. The `Answer` error and the tenant that cannot be entered each log a
  `Warn` with `environment_id` and `error`, a `Debug` once the socket's answer
  context is canceled, by the stop or by a removal that gave up waiting; a
  request that does not decode logs nothing
  (`TestHelperFailureUnderACancelledAnswerIsLoggedAtDebug`).
- `HelperChannel` returns `helperwire.EncodeChannel` of a `unix` channel on the
  socket's path. An environment without an open helper socket answers
  `ErrNotRunning` when it has a row and `ErrGone` when it has none.
- Removal closes the listener, deletes the socket file and waits for the
  connections being served within the caller's `ctx`; it can be repeated.

## The signing socket

For a helper item of the `ssh-agent` convention.

- **The names.** The final name is the hexadecimal form of the first 12 bytes of
  the SHA-256 of the tenant, the environment id and `helper.Path`, each
  preceded by its length as four big-endian bytes: 24 characters, the same
  after a restart. The temporary name, in the same directory, is `.`, the final
  name, `.` and 6 random hexadecimal characters: 32 characters, the length
  `socket-dir` is checked against.
- **`SocketAddress`** returns `<socket-dir>/<final name>`. It touches nothing,
  reads no row and does not need the environment to be open; `helper.Socket`
  is not used.
- **`PlaceSocket`** looks the environment up as the write methods do, then
  answers `ErrUnsupported` without `socket-dir`, and once the carrier has
  stopped it answers the stop error without listening. If this process holds a
  listener at the address and the file there is still its socket, it does
  nothing. Otherwise it listens under the temporary name, registers the
  listener with the stop framework, renames the socket to the final name, which
  replaces a file an earlier process left, and calls `SetUnlinkOnClose(false)`
  so that closing never removes the temporary name, which may belong to
  something else by then. A failed rename closes the listener and leaves no
  temporary file. The final name is not registered for removal at stop; the
  next `PlaceSocket` replaces it or `RemoveSocket` deletes it.
- **`RemoveSocket`** closes this process's listener at the address and the
  connections on it, then deletes the file at the final name. It must delete
  the file itself: `Listener.Close` only removes the name the socket was bound
  under, which is the temporary one. It reads no row, does not need the
  environment to be open, and succeeds when there is nothing to remove.
- **Connections.** Each message is read with `helperwire.ReadAgentMessage` and
  `helperwire.MaxAgentMessage`; a read that fails closes the connection.
  `session-bind@openssh.com` messages (`ParseSessionBind`) set the host key
  remembered for that connection, the last one winning, and are passed on like
  any other message. Each message is answered through `Helpers.Answer` after
  `EnterRegistered`, with `Path` the helper item's path, `Stdin` the message
  without its length prefix and `HostKey` the remembered key, and the `Stdout`
  is written back with its prefix. While stopping, on an `Answer` error and on
  an empty `Stdout` the reply is `helperwire.Failure()` and the connection stays
  open. An error from `Answer` logs a `Warn` with `environment_id` and the
  error, unless the carrier is stopping. A tenant that cannot be entered gives
  the same reply and logs a `Warn` with `environment_id` and the error, a
  `Debug` once the stop has canceled the answer context
  (`TestSigningTenantEntryAStopCancelsIsLoggedAtDebug`). Messages of one
  connection are handled in turn, connections concurrently. A connection counts
  as being served only while a message is answered, so an idle one does not
  hold up `Stop`.

## Closing stale environments

With `stale-after` above zero, `Start` runs a `pkg/loop` loop named
`credential.local.stale` on the module's clock. Its interval is `stale-after`
or one minute, whichever is shorter, and the first round comes one interval
after the start. `Stop` stops the loop before the stop framework, and
`Quiescent` asks the loop, true when there is none.

A round reads, under `tenant.CrossTenant`, the rows whose `host` is this
replica and whose `opened_at` is before now minus `stale-after`, in pages of
100 ordered by `(tenant_id, id)`, whatever state the tenant is in. It skips what
this process holds open. For each row it enters the tenant with
`EnterRegistered` and closes the environment through the same close `Close`
runs, under the lock, after reading the row again. The close is given up, doing
nothing, when this process now holds the environment open, the row is gone, its
`host` is not this replica's any more or its `opened_at` differs from the
scan's. A failure logs a `Warn` with `environment_id` and `error`, does not
stop the round and is tried again the next round; a close logs an `Info`. Only
a failure to read the rows fails the round, which the loop retries with its
default backoff.

## Structure

| File | Holds |
|---|---|
| `local.go` | the package comment, `Locals`, `LocalSpec`, `Kind`, `ErrElsewhere` |
| `module.go`, `config.go` | the module descriptor, the configuration and its validation |
| `carrier.go` | `carrier`, the environment table, `Stat`, the directory declarations, the stop framework, and `stopLevel`, which gives the level of a failure on a socket, Debug once its answer context is canceled |
| `models.go`, `migrations/` | the row type and the migrations |
| `writes.go` | the write, removal and directory methods |
| `helper_socket.go` | the helper socket and `HelperChannel` |
| `signing_socket.go` | the signing socket's three methods and its connections |
| `lifecycle.go` | `Open`, `Close`, the lock and the close steps |
| `stale.go` | the loop that closes stale environments |
| `platform_unix.go`, `platform_windows.go` | the socket path limit, the uid check, whether the platform is supported |

## Running it

The cases use the real `nofollow` and `helperwire` and doubles for
`Deliveries` and `Helpers` (`fakes_test.go`). `helpers_test.go` holds the list
of database engines the shared cases run against; `helpers_integration_test.go`
adds PostgreSQL under the `integration` tag.

Run the touched cases of this package, not the whole module:

```
go -C pkg test ./credential/local/ -run '<TestName>' -count=1
env -C pkg golangci-lint run ./credential/local/...
env -C pkg golangci-lint fmt --diff ./credential/local/...
GOOS=windows GOARCH=amd64 go -C pkg vet ./credential/local/
GOOS=darwin GOARCH=arm64 go -C pkg vet ./credential/local/
go -C pkg vet -tags=integration ./credential/local/
```

The socket cases take their directory from `shortSocketDir`, which makes a
directory named `cs*` directly under `TMPDIR` with `os.MkdirTemp` and fails the
case when a 32-character name would not fit after it. A long `TMPDIR` fails
them: `t.TempDir()` adds the test name and is not used for sockets. Inside a
worktree set `TMPDIR` to a short directory, for example
`<repository root>/.workflow/tmp/cs`, created beforehand. Environment roots use
`t.TempDir()`.

The PostgreSQL cases take a database of their own on the server the compose
stack at the repository root starts. `make deps-up` records the addresses in
`.cache/test-backends.env`, so a direct `go test` exports them first:

```
make deps-up
set -a; eval "$(python3 tools/backends.py env --state .cache/test-backends.env)"; set +a
go -C pkg test -tags=integration ./credential/local/ -run '<TestName>' -count=1
```

An integration run that cannot reach the server fails; it never skips. Waits in
a test go through `coretest.Scale`, which reads `GATE_TIME_SCALE`.

Lint and format run from inside `pkg`; handed an absolute path from outside the
module, `golangci-lint` prints zero issues without loading the packages.
