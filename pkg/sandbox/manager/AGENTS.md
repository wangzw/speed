# pkg/sandbox/manager

The package behind `sandbox.Sandboxes`. It keeps the sandbox records, commands,
labels and slot counters in the database, serialises changes to one sandbox
through a database-backed lease, and drives the compute instance only through
`sandbox.Runtime`. The design is `docs/design/modules/design-sandbox.md`; this
file records what a contributor to the package needs and does not restate it.

## Boundaries

- **The package imports no backend implementation subpackage.** It reaches a
  backend only through `sandbox.Runtime`, so a backend can be swapped without
  touching it. `deps_test.go` pins this.
- **Everything is unexported except what the root package declares.** The
  `manager` type satisfies `sandbox.Sandboxes`; callers hold the interface.
- **Time decisions use the database clock.** A lease, a retry or a grace
  period is judged against the database's current time, never against the
  process clock, so replicas with skewed clocks agree. `lease_until` and
  `attempted_at` are stored as integer milliseconds, and `statements.Now`
  yields the expression for the current millisecond on each dialect.
- **Four tables.** `sandboxes`, `sandbox_labels` and `sandbox_commands` are
  tenant-scoped and embed `tenant.Model`; `sandbox_slots` is not tenant-scoped,
  and its one deployment-wide row carries the empty `scope`
  (`deploymentScope`). The migrations live in `migrations/sqlite` and
  `migrations/postgres`, one file per dialect, embedded as `migrations`.
  Migration `0002_calls_events_arch.sql` adds five `NOT NULL` columns with
  defaults to `sandboxes`: `calls` (false), `calls_holder` (empty),
  `calls_lease_until` (0, epoch milliseconds on the database clock like
  `lease_until`), `resume_pending` (false) and `arch` (empty). Migration
  `0003_preparation.sql` adds `preparation` (`'{}'`), the JSON text of
  `Declaration.Preparation`.
- **Sensitive columns are encrypted.** `sandboxes.env`,
  `sandbox_commands.argv` and `sandbox_commands.dir` use
  `gorm:"serializer:encrypted"`. A column that fails to decode is an internal
  error and wraps no sentinel.

## Structure

| File | Holds |
|---|---|
| `manager.go` | `manager`, `deps`, `newManager` |
| `seams.go` | the internal interfaces below (`callsServer` included), `config`, `sandboxRef`, `leaseMode`, `errIdempotencyTaken`, `frame`, `supervisorCall` |
| `metrics.go` | `instruments`, `newInstruments`, `outcomeOf`, `recordOperation`, `recordRuntime`, `recordCommandsFinished` |
| `shared.go` | `tenantOf`, `cleanupContext`, `pageOf`, `runtimeErr`, which also puts a backend's mount refusal that lacks a `sandbox.MountNotAllowedError` inside one with empty fields |
| `models.go` | the row types, their views (`Calls` and `Arch` included) and the column encoding, `migrations` |
| `events.go` | `stageStateEvent`, the one place a state event is staged |
| `statements.go` | `statements`, `statementsFor`, `finishCommands` |
| `lease.go` | `newLeaser`, the `leaser` and `heldLease` implementation |
| `slots.go` | `newSlotKeeper`, the `slotKeeper` implementation |
| `destroy.go` | `newDestroyer`, the `destroyer` implementation, which stages the destroyed event where a row becomes a tombstone, and the `Destroy` method |
| `declaration.go` | the validation and completion of a declaration (a mount target may not overlap the record, supervisor or scratch directory, nor a path the preparation items write), the same-key comparison, which includes `Calls` and `Preparation`, and the re-validation of a stored row before it resumes, which refuses preparation items the backend no longer honours |
| `query.go` | the `Get` and `List` methods, the read of one live sandbox and the grouped read of label rows |
| `ping.go` | the `Ping` method of `sandbox.Pinger`: one `Runtime.Ping` under `exec-timeout`, no tenant, no database |
| `suspend.go` | the `Suspend` method, which stages the suspended event |
| `resume.go` | the `Resume` method, `resumeStored` that `Create` uses for an existing sandbox, the pending mark of a resume, and the steps `Create` shares under a held lease: the `Ensure` call, `writeEnsured` (the published addresses, the architecture and the resumed event) and the row update |
| `create.go` | the `Create` method, its limit defaults, idempotency-key handling and the undo of a failed start |
| `commands.go` | the helpers the command files share: `visibleCommand`, `headerOnlySend`, `simpleReplyRecv`, `replyCodeErr` |
| `caller.go` | `newSupervisorCaller` |
| `calls_lease.go` | the calls mark: `callsMarkExpired`, `acquireCallsMark`, `renewCallsMark`, `releaseCallsMark` |
| `calls_dispatch.go` | `dispatchCall`: the answer to one outbound request |
| `calls_task.go` | `newCallsServer` and the `serve-calls` task: `callsTasks`, `callsConn`, `maxInFlightCalls` |
| `refresh.go` | `newCommandRefresher` |
| `run.go` | the `Run` method; a spec with `NoTimeout` skips the `command-timeout` read and is stored with `declared_timeout` -1 (`declaredNoTimeout` in `models.go`) so the same-key comparison tells it from a spec without a timeout |
| `command_query.go` | the `Command` and `Commands` methods; `Commands` with an idempotency key reads and refreshes only the key's holder |
| `control.go` | the `Cancel`, `Resize` and `DiscardOutput` methods |
| `io_target.go` | the lookup of a command or sandbox row for the I/O methods |
| `io_stream.go` | the pull-model frame stream and the response-code mapping |
| `io_input.go`, `io_output.go`, `io_file.go` | `WriteInput`; `Output` and its reader; `WriteFile`, `RemoveFile` and `ReadFile` |
| `reconcile*.go` | the reconciliation round, one file per area (see Reconciliation) |

The `supervisorCaller` implementation tries each architecture's supervisor in
turn and, when none answers, places the supervisor again under the lease and
tries once more. Each `Exec` attempt calls `Send` once, and `Send` and `Recv`
run concurrently. When `Exec` did not start, a write by `Send` returns an error,
so the request is never swallowed. `Send` gets the attempt's own context, which
`call` ends before it waits for `Send` to return; an error `Send` returns
because of that is not its failure. Frame-level warnings (oversize, bad kind, no
end frame) are logged by `call`; payload-level ones are logged on the `Recv`
side. A call whose reply ends without an end frame rereads the sandbox's row
under `tenant.CrossTenant` and logs a warning only while the row is still
`running`; a suspended row, a tombstone or no row logs the line at Debug,
because `Suspend` and `Destroy` commit the row before they stop the instance.
A reread that fails keeps the warning.
When `Exec` returns an error and no frame was delivered, bytes that do not
read as a frame are the backend's text about that failure, such as the daemon's
while the instance stops: the attempt answers the `Exec` error, wrapping
`ErrRuntimeUnavailable`, and logs no warning.

`newManager` builds the struct and wires the six seams through
`newLeaser`, `newSlotKeeper`, `newDestroyer`, `newCommandRefresher`,
`newSupervisorCaller` and `newCallsServer`. Each constructor takes the
`*manager` and returns an interface without an error; an implementation reaches
other seams and dependencies through that pointer when it is called, not when it
is built, so a test double swapped in after construction takes effect.

The internal interfaces, each declared in `seams.go`:

- `tunables`: reads the runtime settings.
- `leaser` and `heldLease`: take, renew and release the lease on a sandbox row.
- `slotKeeper`: occupies and vacates the deployment-wide and per-tenant slots
  inside the caller's transaction.
- `destroyer`: runs the steps of `Destroy` on a sandbox in any state.
- `commandRefresher`: asks the supervisor for the state of running commands and
  records the outcome.
- `supervisorCaller`: makes one call to the supervisor in the compute
  instance, trying each architecture's copy in turn.
- `callsServer`: the background part that takes the requests a sandbox sends
  out. `start(tenant, sandboxID)` does not block; `stopAll` ends every
  `serve-calls`, may be called when `start` never ran, and a `start` after it
  does nothing. `Create` and `Resume` call `start` once the `Ensure` has
  succeeded and the lease is handed back, and not when either fails; `stop`
  calls `stopAll` after the reconciliation loop has stopped.

`config` carries the decoded and validated configuration: the image policy,
`AllowRoot`, `ReconcileInterval`, and the supervisor file contents and digests
keyed by `GOARCH`. The image policy is the root package's `sandbox.ImagePolicy`:
`readConfig` builds it with `sandbox.ParseImagePolicy` and names the `images`
item in front of the parser's error, and the declaration checks complete an
image with `sandbox.NormalizeImage` and query the policy with `Allows`. The
package keeps no image rule of its own.

## Assembly

`Module()` returns the descriptor a host registers; the package also registers
it with `core.ProcessRegistry` in `init`. The module is named `ModuleName`
(`sandbox.manager`) and its configuration is mounted under `ConfigNamespace`,
which has the same value.

- **Needs and gives.** It requires `sandbox.Runtime`, `db.Database` and
  `tenant.Catalog`. `settings.Store`, `clock.Clock`,
  `observability.MeterProvider`, `log.Logger` and `outbox.Outbox` are optional:
  without a store each setting reads its declared default, without a meter no
  gauges are registered, and without an outbox `manager.outbox` is nil and no
  state event is published (see State events). It
  provides `sandbox.Sandboxes` and `sandbox.Pinger` exclusively, both from the
  one product, and `quiesce.Quiescer`, which reports
  quiet when reconciliation is off and otherwise follows the loop.
- **Configuration.** The four items (`images`, `allow-root`,
  `reconcile-interval`, `supervisor`), their defaults and their domains are in
  `docs/design/modules/design-sandbox.md` under the host-visible interface.
  `schema()` declares them, `readConfig` decodes and validates them into
  `config`. An error from decoding itself, such as a value of the wrong type, is
  returned as the decoder reports it. It does not wrap `ErrInvalidConfig`; it is
  the config package's `*config.KeyError`, for a wrong type one wrapping
  `config.ErrTypeMismatch`. A value that decodes
  but breaks its domain fails the assembly with `ErrInvalidConfig`. The
  supervisor files are read once, so a missing, unreadable or empty file fails
  there with `ErrInvalidConfig` as well.
- **Settings.** The fourteen items are declared in `settings.go` as in the same
  design document; their texts are in `locales/en-US.json` and
  `locales/zh-CN.json`, which must carry the same keys. This file does not list
  them.
- **Call handlers.** `Init` takes every `sandbox.CallHandler` through
  `core.ResolveAll` and builds the table `manager.callHandlers` keyed by
  `Service()`. It is written only there and read afterwards. A service name that
  `wire.ValidService` rejects, or that two handlers report, fails the assembly
  with an error wrapping `sandbox.ErrInvalidConfig` that names the service. The
  module does not list `CallHandler` among its dependencies.
- **Start.** `start` runs in this order and stops at the first error:
  1. the encryption self-check, a seal and open round trip through the
     database's field encryption, which fails a database assembled without a
     root key;
  2. the startup diagnostics, one `Info` line for each setting that changes what
     the module does without being wrong, and nothing when all is as designed.
     An assembly without an outbox gets one such line, with `setting` `outbox`
     and `value` `false`;
  3. the metric callbacks, when a meter is present;
  4. the reconciliation loop, unless `reconcile-interval` is not positive. It
     runs one round at once, and backs off after a failed round.
- **Stop.** `stop` withdraws the metric callbacks, stops the loop and then
  calls `callsServer.stopAll`, in that order, so a round that is stopping cannot
  start a `serve-calls` after they have ended. It withdraws and stops nothing
  before `start` or after a stop, and it calls `stopAll` every time.

## State events

When the assembly has an outbox, the manager stages one event of type
`sandbox.EventStateSuspended`, `EventStateResumed` or `EventStateDestroyed`,
with a `sandbox.StateChanged` payload, in the transaction that changes the row.
The event is published when that transaction commits and never when it rolls
back. Without an outbox nothing is staged and the operation is otherwise the
same.

- **One place stages.** `stageStateEvent` in `events.go` does nothing when
  `manager.outbox` is nil. A failed `Stage` fails the transaction and with it
  the operation. The error wraps no sentinel, so `outcomeOf` counts it as
  `internal`.
- **Suspended.** Staged by `Suspend` in the transaction that marks the row
  suspended, with reason `SuspendRequested` or `SuspendForced`, and by
  reconciliation step 4 with `SuspendInstanceLost`. Suspending a suspended
  sandbox and a `Suspend` refused with `ErrCommandsRunning` stage nothing. A
  `Runtime.Release` that fails afterwards does not take the event back: the row
  is already suspended.
- **Resumed.** Staged by `writeEnsured` in the transaction that hands the lease
  back after a successful `Ensure`: a `Resume` of a suspended sandbox, a
  `Resume` of a running one (it refreshes the addresses), and a `Create` that
  hits an existing sandbox through `resumeStored`. A new `Create` stages none,
  and neither does a failed `Ensure` or a hand-back that finds the lease taken
  over.
- **Destroyed.** Staged by the destroyer in the transaction that turns a live
  row into a tombstone, so once per sandbox. A row that already is a tombstone
  stages none: a second `Destroy`, a retried removal (step 8), the removal of the
  rows after `Remove` succeeds, and the undo of a failed `Create`, which writes
  its own tombstone before it calls the destroyer. Step 7 destroys through the
  destroyer and so stages one.
- **`resume_pending` marks a resume that has not finished.** `resumeInTx` sets
  it when it takes the lease, on a running row too. `writeEnsured` clears it in
  the transaction that stages the resumed event, and `undoResume` clears it when
  a failed `Ensure` puts the row back to suspended. A failed `Ensure` on a row
  that was already running keeps it for reconciliation. Only a `running` row
  carries it: `Suspend` and step 4 clear it when the row leaves `running`, and
  stage no resumed event, since such a sandbox ends suspended. It is set and
  cleared whether or not there is an outbox, so a deployment that assembles an
  outbox later finds no stale mark.
- **Reconciliation completes the resume.** Step 10 handles a running row whose
  instance runs and whose `resume_pending` is true as it handles a missing
  published address: it takes the lease, calls `Ensure` and writes the result
  through `writeEnsured`, which stages the resumed event and clears the mark. A
  failed `Ensure` leaves the mark for the next round. `placeSupervisor` writes
  through the same function, so its first successful `Ensure` completes a
  pending resume too.
- **`arch` is written once.** `writeEnsured` stores `EnsureResult.Arch` only
  while the row's `arch` is empty and the backend named one, and never changes
  it afterwards. `createRunning`, `resumeStored`, `placeSupervisor` and step 10
  all write through it. Reconciliation does not call `Ensure` only to fill an
  empty `arch`, so a row from before the column stays empty until a later
  write. `Sandbox.Arch` reads it back.
- **An event says what changed, not what is true now.** How often and in what
  order events are delivered depends on the event bus backend, and a suspended
  event can be published before the compute instance is released. A subscriber
  asks `Sandboxes.Get` for the sandbox by its ID and does not infer the state
  from the sequence of events.

## Command input, output and files

`WriteInput`, `Output`, `WriteFile`, `RemoveFile` and `ReadFile` live in the
`io_*.go` files. Every package-level unexported name there starts with `io`;
the prefix marks the names as belonging to this area, so a new name for
another area does not collide with it.

- **They reach the supervisor only through `supervisorCaller`.** Each method
  makes one call with its own `Send` and `Recv`; none of them calls
  `Runtime.Exec` itself. `WriteInput`, `Output`, `WriteFile` and `ReadFile`
  make streaming calls, which `exec-timeout` does not bound. `RemoveFile`
  makes a short call: `exec-timeout` bounds it, so a supervisor that never
  answers ends it with `ErrRuntimeUnavailable` even while the caller's
  context is still valid. The frame encoding is `internal/wire`, and the
  methods never format a frame by hand.
- **Lookup first, without encrypted columns.** Arguments that need no row
  (`Stream`, `Offset`, a path, a `size`) are checked before the lookup, so a
  bad argument on a missing command answers `ErrInvalidRequest`. The lookup
  then answers `ErrCommandNotFound` or `ErrSandboxNotFound` (a tombstone
  counts as missing) and `ErrStateConflict` when the sandbox is not
  `running`. It never reads `env`, `argv` or `dir` and takes no lease.
- **Paths are judged for length here and for form by the supervisor.**
  `ReadFile`, `WriteFile` and `RemoveFile` refuse a path whose encoded header
  frame is over `wire.MaxHeaderPayload` before the lookup, with
  `ErrInvalidRequest` and no call. They do not judge whether a path is in its
  cleaned form. The supervisor answers `invalid` for a `WriteFile` or
  `RemoveFile` path that is not, and for a path of any of the three that the
  file system in the sandbox refuses as too long; `ioCodeErr` maps `invalid`
  to `ErrInvalidRequest`.
- **Input is acknowledged frame by frame.** `WriteInput` sends the header
  frame before it reads the caller's reader, then at most one data frame in
  flight, each of at most `wire.MaxDataPayload` bytes, and waits for its
  acknowledgement. Acknowledged counts are per call, must not decrease and
  must not exceed the bytes sent. A retried `Send` first resends the one
  chunk that was read but not acknowledged. An error from the reader or the
  context ends the call without the end frame, and `closeAfter` does not
  take effect.
- **A peer may answer early.** The supervisor can refuse a request it can
  decide on up front and exit without reading the rest of the frames. A write
  failure after the header frame is therefore recorded locally and `Send`
  returns nil; the response read by `Recv` decides the result. `ok` while
  `Send` has not finished is a contradiction and counts as malformed.
- **Malformed frames wrap `ErrRuntimeUnavailable`.** The manager logs a
  `Warn` with `sandbox_id`, `subcommand` and `cause=malformed` only; logs
  never carry output bytes, input bytes, paths or file contents. A response
  code the subcommand cannot answer, `stale-generation` included, is malformed
  too.
- **The frame stream is a pull-model reader over a push-model call.** The
  call runs in its own goroutine under a context derived from the caller's,
  and hands one frame at a time to the reader, so a reader that stops reading
  blocks `Recv` and nothing is buffered in the process. Frames received before
  the call returned are delivered first. After an end frame the reader
  returns `io.EOF`; otherwise the classified call error. `Close` cancels the
  call, waits for the goroutine and is idempotent. The context given to
  `Output` and `ReadFile` must stay valid until the reader is closed.
- **`Output`'s `Offset()` never blocks.** It changes only in `Read` and never
  reads a frame ahead: it is the offset of the first buffered byte, else the
  end of what was delivered, starting from the requested offset. An offset
  past the delivered end is a jump to the first retained byte and is not an
  error; a backward offset is malformed. A `Read` delivers the bytes of one
  data frame at most and never merges bytes across a jump, so the n bytes of
  one `Read` start at `Offset() - n`. A data frame without bytes moves
  the position to its offset, which is how the supervisor reports that the
  end of the stream jumped to the total length; `Offset()` never decreases.
  A stream that ends without an end frame returns an error wrapping
  `ErrRuntimeUnavailable`, never `io.EOF`, and `Offset()` stays at the next
  undelivered position.
- **`Output` asks for the state once after the grace period.** For a
  following read of a `running` command, a timer on the manager's clock of
  `max(startGrace, execTimeout)` runs from the call, and when it fires with
  the reader still open the manager calls `commandRefresher.refresh` once. The
  result is ignored: the refresher records it, and the supervisor then ends
  the stream. `Close` or the end of the read stops the timer and waits for the
  goroutine.
- **`file-limit` counts actual bytes.** `WriteFile` rejects a negative `size`
  or one over the limit before the call, sends exactly `size` bytes, and
  probes the reader for one more byte before the end frame. A wrong length or
  a reader error sends no end frame, so the supervisor discards its temporary
  file. A `Send` that is invoked again after it consumed the content cannot
  replay it and fails with `ErrRuntimeUnavailable`. `ReadFile` returns only
  after the first frame: a non-`ok` code is returned directly with no reader,
  and the reader counts the bytes it receives and fails with
  `ErrInvalidRequest` past the limit, whatever size the supervisor reported.
- **`WriteFile` checks its options before the lookup.** A `Mode` with any bit
  outside `fs.ModePerm` (a directory bit, `setuid`, `setgid`, `sticky`, a
  symbolic link bit) answers `ErrInvalidRequest` together with the path and
  `size` checks, ahead of the sandbox state. `Mode` and `Parents` travel in
  the request header; zero options send `mode` 0 and `parents` false, which
  the supervisor reads as the defaults. A `not-directory` code, which the
  supervisor answers for a `Parents` path whose level is not a directory,
  maps to `ErrInvalidRequest` like the other refusals.
- **`RemoveFile` refuses a mount target on this side.** After the argument
  checks and the sandbox lookup, a path equal to a declared mount's `Target`
  once both are cleaned with `path.Clean` answers `ErrInvalidRequest` without
  calling the supervisor. A path inside a `Target`, or one that reaches it
  through a symbolic link, is left to the supervisor, which answers
  `mount-target` for it. `WriteFile` has no such check and relies on the
  supervisor alone for a mount's `Target`. The mounts column is decoded with
  `decodeColumnList`, not `decodeDeclaration`, so `env` is never read.
- **A first-frame error comes straight back from the method.** `WriteFile`
  and `RemoveFile` map the response code through `ioCodeErr` and return it;
  nothing is left for a later read. A `RemoveFile` call sends the header and
  the end frame with no content to consume, so a repeated `Send` is harmless,
  and the response is one header followed by the end frame. `remove-file`
  does not answer `not-found`, so that code, like an unknown one, is
  malformed.

## Serving outbound calls

`calls_lease.go`, `calls_dispatch.go` and `calls_task.go` implement
`callsServer`: the `serve-calls` connection that carries the requests a sandbox
sends to the host.

- **`serve-calls` is one more `supervisorCaller` call.** The task makes it with
  `Sub: serve-calls`, `Streaming: true` and `Serve: true`, and `FrameLimit` set
  to `wire.CallFrameLimit(limit)`. `Serve` marks a call that lasts as long as
  the connection: no end frame is expected, so a reply stream that ends without
  one is a normal end and not `truncated`, and no `exec` runtime duration is
  recorded for it. A caller that sets `Serve` sets `Streaming` as well, which
  keeps the `exec-timeout` off the call. `FrameLimit`, when positive, replaces
  the fixed limit on the payload of a reply frame, because a request frame may
  carry a body up to the call limit; the smaller limits on data and
  acknowledgement frames stay. `limit` is `call-limit` capped at
  `wire.MaxCallLimit`, read once when the connection opens, and it is also the
  `CallLimit` of the header frame.
- **The calls mark is not the lease.** `calls_holder` and `calls_lease_until`
  say which replica serves a sandbox. Taking, renewing and clearing them are
  single conditional statements on the database clock, and none of them reads
  or changes `generation` or `lease_until`: a held lease does not stop
  `serve-calls` from starting, and `serve-calls` takes no lease.
  `statements.callsMarkExpired` is the one predicate for "the mark is free to
  take" (`calls`, `running`, expiry reached), shared by the acquisition and by
  step 12 of reconciliation. A renewal and a release name the holder, so a mark
  that has changed hands is never touched.
- **`HandleCall` runs under the sandbox's tenant through
  `Catalog.EnterRegistered`.** A tenant identifier may be written into a context
  only by the resolving layer and by the roster's two entries (see
  `pkg/tenant/AGENTS.md`), so the manager cannot set it on its own. `Enter`
  refuses a disabled or deleted tenant, and the sandbox of such a tenant must
  still be served; `EnterRegistered` lets any state through and refuses only an
  identifier the roster does not have, which is answered with code 1. A tenant
  not entered logs an Error, or a Debug once the connection's context is
  canceled: `stopAll` cancels it, and so does the task when the calls mark is
  lost or its renewal fails, and when the `serve-calls` call returns with
  requests still being answered. A passed deadline, or a cancellation error
  under a live context, is still an Error
  (`TestCallTenantNotEnteredUnderACancelledContextIsLoggedAtDebug`). The
  handler gets the sandbox of the connection, never an identifier from the
  request body. A request body is checked against the smaller of the
  connection's `CallLimit` and the current `call-limit`, a reply against the
  connection's `CallLimit`.
- **The answer is always a reply.** A service no handler takes is code 68;
  everything else that goes wrong is code 1 with a cause cut to
  `wire.MaxCallCause` at a character boundary: an oversize request or reply, a
  timeout (`call-timeout`), an error from the handler (its `Error()` text), a
  panic (a fixed text, and the log carries the panic value but not the request)
  and too many requests in progress.
- **At most `maxInFlightCalls` (32) requests of one sandbox are in progress at
  once.** Any process in the sandbox can send requests, so a request past the
  limit is answered with code 1 without reaching a handler.
- **A reply waits for `Send` only while it runs; a refusal waits at most
  `call-timeout`.** Up to `maxInFlightCalls` replies queue for `Send`. A reply
  that finds the queue full waits for room until the attempt's `Send` has
  returned, and is dropped after that. The code 1 reply to a request past the
  limit is queued by `Recv` itself, so its wait also ends after `call-timeout`
  (read when the wait starts, on the manager's clock): then `Recv` fails the
  connection with `errRefusalNotQueued`, naming the request, and the task gives
  up as for any failed call, with one warning. The supervisor waits for every
  answer without a time limit, so a refusal is never dropped while `Send` may
  still write it. A sandbox that stops reading standard input while it keeps
  sending requests therefore cannot hold `Recv`, and with it the call, open:
  not past `call-timeout` while `Send` is stuck writing, and not at all after
  the connection has ended.
- **The task hangs on no caller's context.** `start(tenant, sandboxID)` returns
  at once. The task runs under a root context that `callsTasks` owns, never
  under the context of the `Create`, `Resume` or reconciliation round that
  called it, since those end while the connection lives on. `start` does
  nothing for a sandbox this replica already serves, and nothing after
  `stopAll`. A task that is still winding down counts as serving, so a `start`
  for its sandbox in that time is ignored; step 12 of reconciliation starts the
  next task once the old one has cleared the mark. The task takes the mark
  first and ends quietly when it is not free.
- **A task gives up for one of four reasons**: the call returns (the
  connection closed, `Exec` failed, or a frame arrived that is not a request
  or does not decode), the renewal fails or finds the mark lost, the sandbox
  leaves `running` (the renewal is conditional on `running`, so it is the
  renewal that finds out), or `stopAll`. It then cancels the context in-flight
  handlers run under, waits for them, clears the mark with `cleanupContext` and
  leaves the table. It does not reconnect; step 12 of reconciliation starts
  the next task. The renewal runs every quarter of `lease-duration` on the
  manager's clock.
- **`stopAll(ctx)` cancels the root context and waits** for every task to finish
  its clean-up or for `ctx` to end, whichever comes first; the tasks left are
  ended by the process exit. It can be called when `start` never ran and more
  than once.
- **Logs.** A task that ends without an error, or whose context is canceled
  because the module stops, logs at Debug; any other end, a passed deadline
  included, is one `Warn` with `sandbox_id` and `cause`
  (`TestCallsTaskEndIsDebugOnlyUnderACancelledContext`). A
  mark that cannot be cleared adds one more `Warn` (`sandbox calls mark not
  cleared`, with `sandbox_id` and `cause`), whichever way the task ended. A
  panic of a handler is logged at `Error` with the panic value; logs never
  carry a request or reply body.

## Reconciliation

`reconcileOnce` runs one round; the steps are in the "对账" section of
`docs/design/modules/design-sandbox.md` (lines 840-860). It builds no loop of
its own: the module's loop calls it every `reconcile-interval`, and an error it
returns is logged by that loop. A round reads the rows first and the backend
second, and it works under `tenant.CrossTenant`.

| File | Holds |
|---|---|
| `reconcile.go` | `reconcileOnce`, `reconcileState`, `classifyForReconcile`, steps 1 to 3 and 9, the dispatch of dispositions and the round summary |
| `reconcile_lost.go` | steps 4, 5 and 6: instances that are lost, released or left with unfinished commands |
| `reconcile_destroy.go` | steps 7 and 8: sandboxes of deleted tenants and tombstones |
| `reconcile_running.go` | step 10: command states, the missing published address and a pending resume |
| `reconcile_slots.go` | step 11: the slot count check |
| `reconcile_calls.go` | step 12: `serve-calls` for running sandboxes that nobody serves |
| `reconcile_gauges.go` | `registerGauges`, the `sandbox.sandboxes` gauge |

Step 4 stages the suspended event, with reason `SuspendInstanceLost`, in the
transaction that suspends the row, and clears `resume_pending` there. Step 10
applies to a running row whose instance runs when a command is running, the
published address is NULL or `resume_pending` is true; the last two go through
`ensurePublished`, which calls `Ensure` and writes through `writeEnsured`. See
State events.

Each sandbox gets at most one disposition per round, and a sandbox whose lease
is held is left to the next round. At most 16 dispositions run at the same
time, and the round returns after all of them finish. One sandbox failing does
not stop the others and does not make `reconcileOnce` return an error. Three
things do: a failed read of the rows (step 1), a failed `Observe` (step 2) and a
failed step 11. When the round's context is canceled (the module is stopping),
step 11 is skipped, and an error it meets once the context is canceled is
logged at Debug and not returned; after a passed deadline the step runs and
its failure is returned (`TestReconcileSlotsLeftUncheckedOnlyUnderACancelledRound`).

Each step has an action name. It is the `action` of the
`sandbox.reconcile.actions` counter, and it is the `operation` field of the
warning "对账的一次处置失败" (`sandbox_id`, `operation`, `cause`):

| Step | Name |
|---|---|
| 4 | `suspend-lost` |
| 5 | `release` |
| 6 | `commands-lost` |
| 7 | `destroy-tenant-deleted` |
| 8 | `remove-tombstone` |
| 9 | `remove-orphan` |
| 10, publishing the address or completing a resume | `ensure-published` |
| 11 | `slots-corrected` |
| 12 | `serve-calls` |

The `operation` is `refresh-commands` when step 10 fails to ask for the state of
a command. Commands that step 4 marks `lost` along with the sandbox are not
counted again as `commands-lost`. A sandbox whose tenant is deleted takes
step 7 only among the dispositions. A busy or missing sandbox, a row whose `generation` or state
changed since it was read, and a command refresh that finds the row no longer
running (`ErrStateConflict`) are skipped without a log line. A failed refresh
rereads the row for this: a row that is gone or no longer `running` counts as
no longer running, and one that still runs logs the warning. A round whose context
is canceled logs at Debug instead of Warn; a passed deadline, or a cancellation
error under a live context, still logs the warning
(`TestReconcileFailureIsDebugOnlyUnderACancelledRound`).

A tombstone that cannot be removed logs "墓碑的计算实例连续删不掉" on every
failure. Its `attempts` is the number of consecutive failures in this process
and returns to zero when a removal succeeds. A failure after the round's
context is canceled (the module is stopping) logs at Debug, does not count and
logs no such warning; after a passed deadline it counts and logs the warning
(`TestReconcileTombstoneFailureIsQuietOnlyUnderACancelledRound`).

Step 12 is not a disposition. After the dispositions have finished, the round
goes through the rows it read in step 1 once more and calls
`callsServer.start` for each row that is `running`, has `Calls` set, has a
calls mark that has expired on the database clock (read by the same statement
as step 1, through `statements.callsMarkExpired`) and whose compute instance
step 2 observed running. The last condition is not in the design: a `running`
row without a running instance is suspended by step 4 in the same round, and a
`serve-calls` started for it would only fail. The step ignores the lease, since
the mark and the lease are independent, so a sandbox that has another
disposition, or whose lease is held, still gets `serve-calls`. It also does not
look at the tenant: a sandbox of a deleted tenant that is still `running`
(step 7 failed or skipped it) is served until it is destroyed. At most one
`start` is called for a sandbox in a round, and the step does not wait for it.

The `serve-calls` counter counts the calls to `start`, not the marks taken,
because `start` returns nothing. A row whose mark another replica takes in the
meantime, or whose sandbox step 7 has just destroyed (the acquisition needs a
`running` row), is counted all the same, and replicas that see the same expired
mark each count one.

To test it, build the manager with `newTestManager` and call `reconcileOnce`
directly. Case names start with `TestReconcileOnce`, `TestClassifyForReconcile`
or `TestRegisterGauges`; those of step 12 are `TestReconcileServes*` and
`TestReconcileSkipsHeldCalls`, and they record the `start` calls on a
`fakeCallsServer`. Run the touched cases by name as described under
Tests, including against the compose PostgreSQL with the `integration` tag.

## Tests

A case that needs the seams builds its manager with
`newTestManager(t, engine, ...option)` from `fakes_test.go`. It opens a real
database for the engine, SQLite by default, and installs the doubles declared
there for each seam (`fakeRuntime`, `fakeTunables`, `fakeLeaser`, `fakeSlots`,
`fakeDestroyer`, `fakeRefresher`, `fakeCaller`); an option puts a real
implementation back. A case that checks rows, statements or codecs opens the
database itself with `openSandboxDatabase`, and a pure case such as the image
policy or the metrics opens none.

The manager has no outbox unless the case passes `withOutbox()`, which assembles
a `fakeTxOutbox`. It writes each staged event to the table `fake_outbox_events`
in the test database through the session `Stage` is handed, and keeps two
promises of the real outbox. An event is visible only inside the transaction
that staged it until that transaction commits, and a rollback removes it with
the row change. A session that is not in a transaction gets
`outbox.ErrNoTransaction`. `staged(t)` returns the committed events,
`stagedIn(t, session)` those a session sees, `failWith(err)` makes every later
`Stage` fail, and `attempts` records each `Stage` made inside a transaction.

`helpers_test.go` holds the list of engines the shared cases run against,
`forEachEngine` and `openSandboxDatabase`. The database it delivers registers
`catalog.Module()`, so the tenant filter is installed as in production. Rows a
case writes or reads directly go through a context from `tenant.CrossTenant`
or one that entered a tenant; `helpers_integration_test.go` adds the
PostgreSQL engine under the `integration` tag.

Run the touched tests of this package, not the whole module:

```sh
go -C pkg test ./sandbox/manager/... -run '<TestName>' -count=1
```

The PostgreSQL cases take a database of their own on the server the compose
stack at the repository root starts, through `pkg/internal/pgpool/pgtest`.
`make deps-up` allocates free loopback ports for this checkout and records them
in `.cache/test-backends.env`, so the server is usually not at
`127.0.0.1:5432`. A direct `go test` therefore exports the addresses first:

```sh
make deps-up
set -a; eval "$(python3 tools/backends.py env --state .cache/test-backends.env)"; set +a
go -C pkg test -tags integration ./sandbox/manager/... -run '<TestName>' -count=1
```

`SPEED_TEST_PG_ADDR` from that output names the server; without it the cases
look for `127.0.0.1:5432`. An integration run that cannot reach the server
fails; it never skips.

Waits in a test go through `coretest.Scale`, which reads `GATE_TIME_SCALE`.

The assembly cases are named by area: `TestConfig*` for decoding and
validation; `TestSettings*`, `TestTunables*`,
`TestTenantMaxSandboxesReadsTenantLayer` and
`TestDefaultLimitsFillsOnlyThreeFields` for the settings; `TestModule*` for the
descriptor; and `TestStart*`, `TestStop*`, `TestReconcile*` and
`TestQuiescent*` for the start and stop sequence.
