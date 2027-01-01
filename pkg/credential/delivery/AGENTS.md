# pkg/credential/delivery

The delivery layer of the credential capability: it carries the credentials a
caller holds into execution environments for the command-line tools running
there. The package implements `Deliveries`, `Helpers` and `credential.Listener`
and declares `Carrier`, which a sandbox or a host implements to take the
environments in. The design is
`docs/design/modules/credential/design-credential-delivery.md`; this file
records what a contributor to the package needs and does not restate it.

## Boundaries

- **The package imports neither `pkg/sandbox` nor `credential.manager`.** It
  reaches credentials only through `credential.Uses`, `credential.Credentials`
  and `credential.Authorizer`, and environments only through `Carrier`.
  `deps_test.go` pins this.
- **The exported contract is the interface to callers and carriers.** The
  methods of `Deliveries`, `Helpers` and `Carrier`, the plan types, the
  sentinels, the event constants and `DeliveryFailed`, and the template syntax
  are fixed once published. Adding a method to `Carrier` breaks every carrier,
  and changing a plan field or the template syntax breaks every caller.
- **Everything else is unexported.** The `deliverer` type satisfies the three
  interfaces; callers hold the interfaces.
- **Convergence is the only writer into an environment's files.** `Sync`, the
  holder queue and the convergence loop all reach the carrier's write methods
  through `converger.converge`, under the environment lease, and nothing else
  in the package calls them. Convergence never calls `credential.Uses.Hold`.
- **Lease decisions use the database clock.** A lease's expiry and its renewal
  are judged against the database's current time, never against the process
  clock, so replicas with skewed clocks agree. Time columns are integer
  milliseconds, and `statements.Now` yields the expression for the current
  millisecond on each dialect. The lifetime of a delivered value, which
  `converge_at` records, is judged against `deliverer.clock`.
- **Two tables, both tenant-scoped.** `credential_delivery_plans` holds one row
  per environment and `credential_deliveries` one row per delivered item, key
  `(tenant_id, kind, id, class, path)`. The `class` is `file`, `helper`,
  `conf` or `socket`. Both embed `tenant.Model`, and the migrations live in
  `migrations/sqlite` and `migrations/postgres`, one `0001_delivery.sql` per
  dialect, embedded as `migrations`.
- **The `plan` column is encrypted** with `gorm:"serializer:encrypted"`. A
  column that fails to decode is an internal error and wraps no sentinel.
- **The template syntax is part of the contract.** `parseTemplate` rejects a
  malformed template with `ErrInvalidPlan`; `render` answers an error wrapping
  `errMissingField` when a referenced alias or field has no value.

## Structure

| File | Holds |
|---|---|
| `delivery.go` | the package comment, `Deliveries`, `Environment` and the plan types |
| `helpers.go` | `Helpers`, `HelperRequest`, `HelperReply` |
| `carrier.go` | `Carrier`, `CarrierInfo` |
| `errors.go` | the six sentinels, whose messages start with `delivery: ` |
| `events.go` | `EventPlanApplied`, `EventDeliveryFailed`, `DeliveryFailed` |
| `items.go` | `itemForm`, the table of calling conventions, `encodePlan`, `decodePlan` |
| `template.go` | `parseTemplate`, `template`, `fieldRef`, `errMissingField` |
| `models.go` | `planRow`, `deliveryRow`, the class constants, the column encoding, `migrations` |
| `statements.go` | `statements`, `statementsFor` |
| `deliverer.go` | `deliverer`, `deps`, `newDelivery`, `wakeQueue` |
| `seams.go` | the internal interfaces below, `config`, `answerRecord`, `errLeaseLost` |
| `carriers.go` | `newCarrierTable` and the `carriers` implementation |
| `metrics.go` | `instruments`, the instrument names, `recordDelivery`, `recordHelperRequest` |
| `audit.go` | the `answerAudit` implementation and the audit vocabulary |
| `answer.go` | `Answer`: the helper item, the route, the alias values and the audit and count of the call |
| `protocols.go` | `valueProtocol`, `lookupValueProtocol`, `normalizeHost` and the `plain` convention |
| `protocol_git.go`, `protocol_aws.go`, `protocol_docker.go` | the `git-credential`, `aws-credential-process` and `docker-credential` conventions |
| `shared.go` | `tenantOf`, `readPlan` |
| `protocol_sshagent.go` | `agentConvention`, `newAgentAnswerer`, `answerAgent` and `agentAliases`: the `ssh-agent` calling convention |
| `failnotes.go` | `reasonOf`, the reason words and `failNotes`, the bound on the logs of failed `ssh-agent` calls |
| `lease.go` | `planLeaser` and `planLease`, the environment lease |
| `converge.go` | `convergeEngine`, `newConverger`, the entry `converge`, steps 1 and 2 |
| `converge_need.go` | `needsConvergence`, `configDigest` |
| `converge_desired.go` | `desiredRow`, the rows of file items, step 3 and the recording of step 4 |
| `converge_helper.go` | the rows of helper items: program, conf file and signing socket |
| `converge_write.go` | step 5: `writeRows`, the carrier calls, directory placement |
| `converge_finish.go` | step 6: `finish` |
| `converge_failed.go` | `reporting`, the once-only failure event |
| `sync.go` | `Sync` |
| `queue.go` | `pendingHolders`, `HolderChanged` |
| `rounds.go` | `convergeRound`, `tenantScope`, `roundConcurrency`, `roundPageSize` |
| `liveness.go` | `livenessRound`, `forgetter` |
| `gauges.go` | `registerGauges`, `pendingTally` |
| `module.go`, `config.go`, `settings.go`, `messages.go`, `start.go` | the module descriptor, the `helper` configuration, the settings, their texts and the start and stop sequence |
| `locales/` | the zh-CN and en-US texts, which must carry the same keys |
| `validate.go`, `aliases.go` | the plan checks and the alias information they read |
| `prepare.go`, `dirs.go`, `apply.go`, `env.go` | `Prepare`; the recorded directories and the hold set; `Apply`; `Env` |
| `status.go`, `withdraw.go`, `forget.go` | `Status`, `Withdraw`, `Forget` |

`newDelivery` fills the defaults, picks `statements` for the dialect, builds the
instruments and wires the seams through `newConverger`, `newLeaser`,
`newHolderQueue`, `newAgentAnswerer` and `newAnswerAudit`. Each constructor
takes the `*deliverer` and returns an interface without an error; an
implementation reaches other seams and dependencies through that pointer when it
is called, not when it is built, so a test double swapped in after construction
takes effect.

The internal interfaces, each declared in `seams.go`:

- `tunables`: reads the five runtime settings, `convergeInterval`,
  `leaseDuration`, `helperRetry`, `livenessInterval` and `writeTimeout`. A value
  that cannot be read or is out of its domain yields the default and an `Error`
  line.
- `carriers`: `carrier(kind)` and `list()`, the carriers by kind. `Init` builds
  the table from every `Carrier` the host delivers and fails on an empty or a
  repeated kind.
- `converger`: `converge(ctx, env, fg)`, the single entry of convergence. With
  `fg` true the caller waits for the lease; with `fg` false an environment
  whose lease is held elsewhere is skipped and `converge` answers nil.
- `leaser` and `heldLease`: `acquire` takes the environment lease and
  `heldLease` holds it; `heldLease` has `leaseContext`, `check` and `release`.
  `errLeaseLost` tells a write inside the lease to give up.
- `holderQueue`: `push` and `drain`, the environments waiting for a background
  convergence, one entry per environment. `drain` is the body of the queue
  loop.
- `agentAnswerer`: `answerAgent`, the answer to a call under the `ssh-agent`
  convention.
- `answerAudit`: `record`, which writes the audit row of one answer.

`config` carries the decoded and validated configuration: the helper program
contents and their SHA-256 digests keyed by architecture in the `GOARCH`
spelling. The shared helpers are `tenantOf`, which answers an error wrapping
`ErrNotFound` when the context carries no tenant, and `readPlan`, which filters
by tenant explicitly. `wakeQueue`, a method of `deliverer`, wakes the holder
queue loop through the wake target that `Start` stores and `Stop` clears; it
does nothing before `Start` and after `Stop`.

## Plans

- **One set of plan checks.** `validate.go` holds the rules that need neither
  the environment nor the core: item shapes, paths, templates and the signing
  entry. `Prepare` and `Apply` both run it, and the overlap of paths with
  directories is a separate function because `Prepare` checks the plan's
  directories and `Apply` the effective ones. Its data comes from
  `Credentials.Get` and `Credentials.Kinds`, read by `aliasInfo` in
  `aliases.go`. A credential `Get` does not know is not judged: `Preview` and
  `Hold` answer `ErrInvalidUse` for it.
- **`Apply`.** It checks the plan and the environment, then takes the
  environment lease. `Uses.Hold` and the plan row write run inside the lease
  and every write checks the lease first; `Uses.Refresh` and the convergence
  run after it is released. A convergence that answers `ErrBusy` or
  `ErrNotRunning` is a success.
- **What is stored.** The stored plan has no `Dirs` and no `User`: the `dirs`,
  `run_uid` and `run_gid` columns are the only source of the directories and
  the run identity. `Env` classifies a variable it cannot give by the error of
  `Uses.Value`, reading a snapshot only for `ErrUnavailable`; `Status` takes
  the reason of an item that is not delivered from the failure on its rows,
  then from the snapshot, then `pending`, and reports `withdrawn` for every
  item of a withdrawn environment.
- **Removal.** `Withdraw` enters the tenant with `EnterRegistered`, marks the
  plan and empties the desired digest of every row in one transaction, removes
  the things in `removalOrder` (signing sockets, helper programs, conf files,
  files) and deletes a row only once its thing is gone; a row the carrier
  cannot remove stays, and so does the conf file of a helper program that
  stays, and the error wraps the cause. A row under which nothing
  was ever written, none being under way or uncertain, is deleted without
  reaching the carrier. `Forget` releases the environment from the core before
  it deletes any row, and never reaches the carrier.

## Convergence

`convergeEngine.converge` runs in this order. Before the lease it reads the
plan row and answers nil when there is no plan, `plan_version` is zero or the
plan is withdrawn. It takes one `Uses.Snapshot` and asks `needsConvergence`,
which holds when the core's change sequence differs from the row's `converged`
(an empty `converged` differs), `converge_at` has passed, `rewrite` is set, or
`config_digest` differs from `configDigest`, the digest of the enabled
credential kinds, the configured providers, the helper program digests and
the `helper-retry` setting. When none holds it touches neither the carrier nor
the lease. Otherwise it calls `Carrier.Stat`, which ends the convergence when
the environment is not running, and gathers values with `Uses.Refresh` and
`Uses.Directory` (`prefetch`). A gathering that fails does not stop the
convergence: the missing aliases count as having no value, and a directory
whose `Directory` answers `credential.ErrUnavailable` is left for later
without making the convergence incomplete.

Then `leases.acquire` takes the lease, and the steps run inside it:

1. `begin` locks the plan row and rereads it. When `rewrite` is set, it marks
   every delivery row of the environment uncertain, clears the placed mark of
   every directory, empties `converged` and clears `rewrite`.
2. `run` records the instant on `deliverer.clock`, takes a new `Snapshot` and
   marks the directories whose alias has the reason `deleted` as lost.
3. `desiredRows` works out what each delivery row should hold: `desiredFiles`
   for file items and `desiredHelpers` for helper items.
4. `record` brings the delivery table to that state: it inserts the rows that
   are wanted and missing, sets `desired_digest` and `reason` on the others,
   and empties the digest of a row whose item left the plan.
5. `writeRows` makes the carrier calls for the rows and directories that are
   not in line. `deliveryRows` puts the rows whose thing should no longer
   exist first, in `removalOrder`, and the others after them by class and
   path. A helper program thus leaves before its conf file, as in `Withdraw`,
   and when its removal fails or is cut short the conf row is left for the
   next convergence (`writeState.heldConfs`). A call made meanwhile or after
   a failure finds both and is answered through the channel, or finds no
   program.
6. `finish` records `converged`, `converge_at` and `config_digest`.

Steps 1, 4 and 6 and each write of step 5 run in a transaction that begins
with `heldLease.check`, which locks the plan row and answers `errLeaseLost`
when the token is no longer this lease's. Steps 2 and 3 open no transaction:
they ask the core and the carrier and write nothing. `errLeaseLost` comes back wrapped and
the caller treats it as an outcome, not a failure: the loops and the queue
test it with `errors.Is`, and a foreground caller gets it as it is. Carrier
calls take their context from `heldLease.leaseContext`, so a lost lease cancels
them. `Refresh` and `Directory` are never called inside the lease.

`finish` writes its three columns only when every row is in line, nothing was
deferred, every directory that is not lost is placed or was unavailable this
time, no alias has the reason `pending`, and the plan row still has the
`plan_version` and lease token step 1 read; the last two are conditions of the
update statement itself. Otherwise the environment stays due.

### Delivery rows

The `class` of a row decides what it holds:

| Class | `path` | Content and mode |
|---|---|---|
| `file` | the file item's `Path` | the rendered template, `FileTarget.Mode` or `0600` |
| `helper` | the helper item's `Path` | the helper program of the architecture `Stat` reports, `0755` |
| `conf` | the helper item's `Path` plus `.conf` | the file `helperwire.WriteConf` writes, `0644` |
| `socket` | the helper item's `Path`; `socket` holds the listening path | nothing; an `ssh-agent` item only |

`desired_digest` is the SHA-256 of content and mode, and empty means the thing
should not exist. `written_digest` is what the carrier last took, and empty
means nothing was written. A row is written when the two digests differ, when
`uncertain` is set, or when `writing` is still set from an interrupted call. A
file row, a helper program or a conf file is written with `WriteFile` and
removed with `RemoveFile`; a socket row is placed with `PlaceSocket` and
removed with `RemoveSocket`. A row is deleted only when both digests are empty
and its content is certain. The program row's digest comes from
`config.helperDigests`, so the binary is not hashed again.

The `socket` column of a socket row is where the carrier last placed the
socket. Step 4 leaves it alone and a successful `PlaceSocket` replaces it.
When the helper item now listens elsewhere, step 5 first calls `RemoveSocket`
for the recorded location, which obeys the same rules as any other call, and
only then `PlaceSocket` for the new one. A failure of either leaves the row at
the old location, so the next convergence removes it again.

An item that keeps its current state (an alias with outcome `keep`) leaves a
certain row alone, renders again an uncertain one, and inserts nothing when
there is no row. An `ssh-agent` helper item has its three rows whether or not
any alias has a value. For every other convention the program and conf rows
exist when a route's alias has a value. When the architecture is not known yet,
or the configuration has no program for it, the whole helper item is deferred.
When the carrier cannot give the helper channel, only the conf row is deferred.
A deferred row stays as it is, and the environment is not recorded as
converged.

`reason` on a delivery row is one of the twelve `credential.Reason` values the
snapshot gives for an alias without a value, `write-failed` when the carrier
could not take the thing (or the helper channel was unusable), or
`unsupported` for a helper item the configuration has no program for in the
environment's architecture. Step 4 clears the reason of a row whose thing
should exist again, except `write-failed`, which stays until the thing is
delivered. A row that step 5 finds already in line counts as delivered and
loses its reason and `failure_notified`. A directory that could not be placed
carries `place-failed` in its entry of the plan row's `dirs`.

### Writing

Step 5 marks a row `writing` and commits that before the carrier call, so a
call whose outcome is unknown is redone. Each call is bounded by
`write-timeout`, read at the call, and a call cut short by it leaves the row
`writing`. What a carrier answers decides the rest of the step:

- `ErrNotRunning` and `ErrBusy` stop the step without a failure; the
  environment stays due.
- `ErrGone` stops the step. The lease is released first and `forget` is called
  after; the convergence answers nil when `forget` succeeds and an error
  wrapping the error of `forget` when it fails.
- Any other error is logged at `Warn`, recorded on the row (`writing` cleared,
  `uncertain` set, reason `write-failed`) and reported, and the remaining rows
  are still tried. The convergence then answers an error saying how many
  deliveries failed.

After a successful call the row records the written digest, the versions and
the earliest expiry of the values it came from, and clears `writing`,
`uncertain`, `reason` and `failure_notified`. Directories that are not lost,
not placed and have a location go through `PlaceDir`; the plan row's `dirs`
marks them placed, and a placed directory is not placed again.

`Forget` is not called directly. `convergeEngine.forget` is a function field
whose default calls `deliverer.Forget`; `deliverer.forgetter` hands the same
function to the liveness round, and a test replaces the field with a recorder.
The convergence and the rounds therefore do not depend on how `Forget` is
implemented.

### The failure event

A delivery that cannot be written, or a directory that cannot be placed,
publishes `EventDeliveryFailed` with `DeliveryFailed{Kind, EnvironmentID, Path}`
once. `Path` is the plan item's: the helper item's `Path` for its conf file as
well, and the `Target` of a directory. The row's `failure_notified`, or the
`Notified` mark of the directory entry, is set in the same transaction that
records the failure, and a repeated failure of the same thing publishes
nothing. A successful delivery clears the mark, so a later failure is reported
again. With an outbox in the assembly the
event is staged in the transaction that records the failure, so a rolled-back
transaction leaves no event. Without an outbox, and with a bus, the event is
published after the transaction commits and a publication that fails is logged
at `Warn` and does not stop the convergence. With neither, the failure is only
logged and counted.

### Sync

`Sync` answers nil when the environment has no plan. Otherwise it sets
`rewrite` on the plan row without the lease, so that whichever convergence
runs next rewrites every row, and then calls `converge` in the foreground. If
the context ends while it waits for the lease, `rewrite` stays set and the
convergence loop does the rewrite.

## Loops

`Start` runs three loops, and their bodies are `convergeRound`,
`livenessRound` and `holderQueue.drain`.

- **Convergence.** `convergeRound` reads, for each carrier kind, the pages of
  `Uses.Sequences` (`roundPageSize` holders at a time), skips the environments
  with no plan or a withdrawn one, and applies `needsConvergence` to the
  sequence the page gave, without a `Snapshot`. Those that need it are
  converged with `fg` false, at most `roundConcurrency` at a time. An
  environment's failure is logged at `Warn` and counted, or at `Debug` and not
  counted once the round's context is canceled; a failure to read the
  sequences or a plan row ends the round with an error and `Start`'s backoff
  runs it again.
- **Liveness.** `livenessRound` only asks `Stat`. It covers every environment
  that has a plan row, including withdrawn ones and those that never held a
  plan, and every holder the core keeps for a carrier kind that has no plan row.
  An environment that answers `ErrGone` goes to `forget` and, once forgotten,
  is logged at `Info` as no longer existing. A holder without a plan row is
  released through it too and logged at `Info` as released. A failed check is
  logged at `Warn`, or at `Debug` once the round's context is canceled.
  Environments that hold only static credentials, whose sequence never
  changes, are covered by this round.
- **Queue.** `HolderChanged` ignores a holder whose kind has no carrier and
  otherwise calls `push`, which adds the environment to the queue if it is not
  there and wakes the queue loop through `wakeQueue`. It never waits.
  `drain` takes what the queue holds, converges it in the background way, at
  most `queueDrainLimit` at a time, and puts back what it had not started when
  the context ends. An environment that cannot get the lease is dropped, which
  is the normal case while `Apply` holds it; the convergence loop reaches it
  later.

All three enter an environment's tenant with `EnterRegistered`, after
`TxCatalog.GetTx` has shown the tenant is not deleted. A disabled tenant's
environments are still converged; a deleted tenant's rows are left where they
are. `tenantScope` asks once per tenant in a round.

## Metrics and logs

- `credential.deliveries` counts one carrier call with the labels `carrier`,
  `form` and `outcome`. `form` is `file` for a file row and `helper` for a
  helper program, conf or socket row; `outcome` is `written`, `removed`,
  `failed`, or `canceled` for a call cut short because the convergence's
  context was canceled. A call cut short by a passed deadline is `failed`.
- `credential.deliveries.pending`, registered by `registerGauges`, is the
  number of environments the latest convergence round judged to need a
  convergence, by `carrier`. It is kept in the `pendingTally` of the
  convergence engine, so reading it touches no database and queue activity
  between two rounds is not in it. Before a round has ended it reports
  nothing, and a `converger` that is not a `tallyKeeper`, such as a test
  double, reports nothing either. A nil meter registers nothing.
- Logs carry the kind, the environment id, the path and the cause, never a
  value, rendered content or a helper request; a failed call of the `ssh-agent`
  convention carries the alias, the operation and the reason instead of the path
  and the cause. A write the environment could not take is logged at `Warn`, an
  environment that no longer exists at `Info`, the end of a convergence round at
  `Debug` with `duration_ms`, `converged` and `failed`, and a queued environment
  that did not converge at `Debug`.

## Assembly

`Module()` returns the descriptor a host registers. The module is named
`ModuleName` (`credential.delivery`).

- **Needs and gives.** It requires `db.Database`, `tenant.Catalog`,
  `catalog.TxCatalog`, `credential.Uses`, `credential.Credentials` and
  `credential.Authorizer`. The event bus, the transactional outbox, the audit
  writer, `settings.Store`, `clock.Clock`, `observability.MeterProvider` and
  `log.Logger` are optional; `Carrier` is not listed, `Init` collects it. It
  provides `Deliveries` and `Helpers` exclusively, and `credential.Listener`
  and `quiesce.Quiescer` without exclusivity. `Quiescent` reports quiet when
  all three loops are idle or not running and no timed loop's timer is due
  without its round having been woken.
- **Carriers.** `Init` takes every `Carrier` the host delivers through
  `core.ResolveAll`. A carrier with an empty kind, or two with the same kind,
  fails the assembly.
- **Configuration.** The `helper` item names the helper program files, one per
  architecture, built for the architecture they run on; `Prepare` reads the
  files and `New` builds the product from what it read, so each file is read
  once per assembly. The five settings are declared in `settings.go`, with their
  defaults and domains in the design; their texts are in `locales/en-US.json`
  and `locales/zh-CN.json`. This file does not list them.
- **Start.** `Start` checks that field encryption works, which fails an
  assembly without a root key, writes the startup diagnostics, registers the
  metric callbacks when a meter is present and starts three loops: convergence,
  liveness and the holder queue. The convergence loop runs one round when it
  starts. The two timed loops reread their interval from the settings each time
  they arm their timer. `Start` also stores the wake target `wakeQueue` calls.
- **Stop.** `Stop` clears the wake target, withdraws the callbacks and stops the
  timers and the loops. It does nothing before `Start` or after a stop.

## Answering helper calls

`Answer` finds the helper item of the environment's plan by its cleaned path
and answers it under the calling convention the item names. An `ssh-agent`
item goes to `agentAnswerer` as soon as the item is found, before the
convention table is consulted. Every other convention is a `valueProtocol` in
`protocols.go`, found by `lookupValueProtocol` (false for `ssh-agent` and for an
unknown name): `parse` reads the arguments and the standard input, `reply`
writes the answer from the rendered slots, and `none` writes the "no
credential" answer. The conventions read no database and
call neither the core nor the carrier, so a case of a convention needs no
delivery. The table in `items.go` and the conventions here must name the same
conventions and slots; a new convention goes into both.

- **No credential is an answer, a failure is an error.** `Answer` answers the
  convention's "no credential" when the plan is withdrawn, no route matches,
  the core answers `ErrNotFound`, `ErrInvalidUse`, `ErrUnavailable`,
  `ErrUpstream` or `ErrBadParams` for an alias, a referenced field has no
  value, or the rendered content cannot be written under the convention (a git
  slot holding a line break or a NUL byte, a JSON slot that is not valid
  UTF-8). Anything else is an error that wraps its cause: a database failure, an
  ended context, a failing `Carrier.Stat` or `Carrier.SocketAddress`, or any
  other rendering error. The call then fails, which tells a tool a broken
  platform from a missing credential.
- **Before the helper item is known, an error and no record.** No tenant in the
  context, no plan for the environment and no helper item at the path wrap
  `ErrNotFound`; a kind without a registered carrier wraps `ErrUnsupported`; an
  item that names an unknown convention is an error of its own. The convention
  is not known in these cases, so the calls are neither audited nor counted.
- **Only fetches are recorded.** The audit row and the
  `credential.helper.requests` count belong to the calls that ask for a
  credential: `get` of `git-credential` and `docker-credential`, and every call
  of `aws-credential-process` and `plain`. `store`, `erase`, `list` and an
  unknown action answer without either, because they hand nothing out. A fetch
  that ends in an error is recorded too. The audit result is `success`,
  `no-credential` or `failed`, and the `outcome` attribute of the count is the
  same word, taken from the same function, `auditOutcome`.
- **Routes.** The first route whose host is empty or equals the host of the
  request answers. The route's host and the request's host go through the same
  `normalizeHost`. `aws-credential-process` and `plain` carry no host, so a
  route that names a host never matches under them. Such a route is not an
  error, and nothing answers from it.
- **Expiry.** When the aliases a route uses carry expiry times, the earliest
  one is written: `password_expiry_utc` under `git-credential`, `Expiration`
  under `aws-credential-process`.
- **Values and time.** A value in the snapshot is used when it has one, and the
  core's `Value` is called for the others. `Carrier.Stat` is called only when a
  slot contains `${root}`. `Answer` sets no time limit of its own: the wait for
  a value is bounded by the core and the rest by the context the carrier hands
  in.
- **git runs the helper through `sh -c`.** A `credential.helper` value is
  executed as a shell command, so a helper path with a space or a shell
  metacharacter has to be quoted by whoever writes the configuration. git sends
  `get` with whatever attributes it holds, `wwwauth[]` lines included, which the
  parse tolerates, and sends `store` to every helper after each successful
  operation; that is answered with a zero exit and no output. A password that
  has expired is dropped, and the same git process does not ask the same helper
  again. To fetch again, start a new git process.

## The ssh-agent convention

`protocol_sshagent.go` answers the calls of a helper item whose convention is
`ssh-agent`. It sits behind the `agentAnswerer` seam: the caller finds the
helper item by `Path` and decides `withdrawn`, and `answerAgent` reads neither
the plan nor the withdrawal marker. `HelperRequest.Stdin` is one agent message
and `Stdout` the reply, both without the length prefix. `ExitCode` is always
zero and `answerAgent` never returns an error: every failure is
`SSH_AGENT_FAILURE`.

- **Aliases.** They come from the `key` slot of every route of the helper
  item, in route order, each once, whatever the route's `Host` (`agentAliases`).
  A slot that does not parse, or is not a lone `${alias.key}`, names none.
- **Listing** asks `Uses.Keys` of each alias in order, merges the keys by their
  blob so that each is listed once with the comment it first came with, and
  leaves out an alias whose `Keys` fails, logging it with the operation `list`.
  It writes no answer row.
- **Signing** asks `Keys` alias by alias and gives the request to the first
  alias that holds the key, with the request's key, data and flags and the
  `HostKey` of `HelperRequest`; the aliases after it are not asked. A request
  that reaches `Uses.Sign` is audited by the core, so `answerAgent` writes no
  answer row for it, whether `Sign` succeeds or fails; a failed `Keys` is logged
  with the operation `keys` and a failed `Sign` with `sign`. It writes one row
  when no alias holds the key: `answerNone` with no aliases when every `Keys`
  call succeeded, `answerUnavailable` with the aliases whose `Keys` failed when
  some did, its `Reason` the distinct reasons of those aliases, sorted and
  joined by commas, under the detail key `reason`. In both rows `Host` is empty
  and the row carries no key, data or signature. A sign request that does not
  parse is not audited.
- **Failure logs.** `reasonOf(ctx, err)` names the reason of a failed `Keys` or
  `Sign`: `canceled` once ctx has ended, whatever err wraps, else
  `unavailable` for `credential.ErrUnavailable`, `upstream` for
  `credential.ErrUpstream` and `error` for anything else. `agentConvention.failed`
  logs `kind`, `environment_id`, `alias`, `op` and `reason`, `unavailable` at
  `Info` and the others at `Warn`, never the error's text, and logs nothing for
  `canceled`. `deliverer.notes`, a `failNotes` keyed by kind, environment,
  alias and operation, lets the same reason through once an hour on
  `deliverer.clock`; a success of the operation for the alias clears its entry,
  and a new entry first drops those an hour old, then empties the table when it
  holds `failNotesLimit` (4096) entries.
- **Withdrawn environments** answer failure to every request, call `Uses` not
  at all, and write an `answerNone` row without aliases for a sign request that
  parses.
- **The rest.** `session-bind@openssh.com` is answered with success; the host
  key it carries reaches `Sign` through `HostKey`, not through this answer. The
  add, remove, lock and unlock requests, the constrained add that `ssh-add -h`
  sends, the old protocol's types, other extensions, an empty message and one
  over `helperwire.MaxAgentMessage` are answered with failure.
- **Metrics.** Each call counts once in `credential.helper.requests`, protocol
  `ssh-agent`, outcome `success`, `no-credential` or `failed`
  (`agentOutcomeSuccess`, `agentOutcomeNoCredential`, `agentOutcomeFailed`),
  the same words as the results of an answer row.

`TestAnswerAgentMatchesKeyring` checks the answers against
`golang.org/x/crypto/ssh/agent`: the same keys go to `answerAgent` through
`fakeUses` and into an `agent.NewKeyring`, which `agent.ServeAgent` serves over
a `net.Pipe`, and the reply bytes must be equal. The bare keyring would accept
what `answerAgent` refuses, so `agentKeyring` wraps it: it embeds the
`agent.ExtendedAgent`, answers `session-bind@openssh.com` with success, reports
other extensions as unsupported and refuses add, remove, lock and unlock.
`agentServeKeyring` also sends what `ServeAgent` writes to the standard logger
into the test log, so none of it reaches standard error.

## Tests

A case that needs the seams builds its delivery with
`newTestDeliveries(t, engine, ...testOption)` from `fakes_test.go`. It opens a
real database for the engine it is given, builds through `newDelivery` and
swaps in `fakeConverger`, `fakeLeaser`, `fakeHolderQueue` and
`fakeAgentAnswerer` for the converger, leases, queue and agent seams, and a
carrier table that holds one `fakeCarrier`. Unscripted, the converger and the
leaser refuse a context without a tenant with `ErrNotFound`, and the leaser
refuses an environment the tenant has no plan row for in that database. The
answer audit seam keeps its real implementation. The delivery is built with
`fakeTunables`, `fakeUses`, `fakeCredentials` and `fakeAuthorizer`,
`fakeAudit` as the audit writer, and a manual clock. The option
`withRealConstructors` keeps the real implementation of a seam, named by its
constructor: `newConverger`, `newLeaser`, `newHolderQueue` or
`newAgentAnswerer`. The other options replace what the delivery is built with:
`withCarriers`, `withTunables`, `withConfig`, `withClock`, `withLogger`,
`withMeter`, `withUses`, `withCredentials`, `withAuthorizer`, `withAudit`,
`withBus` and `withOutbox`. `fakes_check_test.go` tests the doubles
themselves.

Without `withLogger` the delivery's log is captured and checked when the case
ends: a record at `Warn` or above that the case did not declare with
`td.expectLogs` fails it, and so does a declared record that was never logged.
A case that provokes a warning declares it by message and fields
(`writeFailedLog`, `leaseLostLog`), with what the case does to provoke it.

The convergence cases build a `convergeFixture` with `newConvergeFixture`, or
`newHelperFixture` for a carrier that reports an architecture and gives a helper
channel; both live in `converge_helpers_test.go` and keep the real
`newConverger`. They seed the plan and delivery rows, script the core's values
with `setValue` and `setState`, and replace `convergeEngine.forget` with a
recorder. `stopAtWrites` makes every carrier write answer `ErrBusy`, which
leaves the table as step 4 made it. A case ends with a check that `Hold` was
never called. The round cases use `newRoundFixture` and `newLivenessFixture`
from `rounds_helpers_test.go`, which serve scripted pages of `Sequences`.

`helpers_test.go` holds the list of engines the shared cases run against and
the database opener; `helpers_integration_test.go` adds the PostgreSQL engine
under the `integration` tag. The lease, convergence, write, `Sync` and
liveness cases run on every engine, so the PostgreSQL run exercises the
conditional updates and the row lock, for instance
`TestLeaseCheckLocksPlanRow`, `TestWriteLeaseLostAbandons` and
`TestLivenessForgetsGoneEnvironments`.

The `Answer` cases build their delivery with `newAnswerRig` from
`answer_helpers_test.go`: a delivery with a readable meter and a context in the
test tenant. `rig.plan` writes the plan row of an environment, and the
`answerSnapshotValue` and `answerFetchValue` helpers script what the core
answers for an alias. The conventions' own cases call the convention directly. A
failure message names lengths, never a value or an answer.

Run the touched tests of this package, not the whole module:

```
go -C pkg test ./credential/delivery/... -run '<TestName>' -count=1
```

The PostgreSQL cases take a database of their own on the server the compose
stack at the repository root starts, through `pkg/internal/pgpool/pgtest`.
`make deps-up` allocates free loopback ports for this checkout and records them
in `.cache/test-backends.env`, so a direct `go test` exports the addresses
first:

```
make deps-up
set -a; eval "$(python3 tools/backends.py env --state .cache/test-backends.env)"; set +a
go -C pkg test -tags integration ./credential/delivery/... -run '<TestName>' -count=1
```

An integration run that cannot reach the server fails; it never skips. Waits in
a test go through `coretest.Scale`, which reads `GATE_TIME_SCALE`.

`helper_git_integration_test.go` (`integration` tag) runs the host's real git
against the real `Answer`. Each case builds the helper program with
`go build` of its import path, `github.com/vislake/speed/pkg/credential/helper`,
with `CGO_ENABLED=0` for the host's system and architecture, serves a unix
socket from the test that decodes each request with `helperwire.DecodeRequest`,
calls `Answer` and writes the reply back, and puts a `.conf` of the `unix`
channel, with a `retry_for` of `0s`, beside the program. An `Answer` error fails
the case and closes the connection. The repositories come from
`internal/gittest`. It needs `git`, `git http-backend` and `go` on `PATH` and
the loopback network, and starts no compose backend and no Docker. A missing
tool fails the case and names the tool.

- **The socket path has to be short.** A unix socket path holds 107 bytes on
  Linux and 103 on darwin, so a checkout's deep `TMPDIR` can overflow it. Point
  `TMPDIR` at a short directory; the case makes its socket directory under it
  and fails with the path length and `TMPDIR`'s length when the path is over 107
  bytes. The check knows no darwin limit: a path of 104 to 107 bytes passes it
  and fails when the socket is listened on.
- **The helper path has to be plain.** git runs `credential.helper` through
  `sh -c`, so the case fails, and says to point `TMPDIR` at a plain directory,
  when the helper's path holds white space or a character the shell reads.
- **git gets an explicit environment and a working directory.** The case drops
  `GIT_*`, `SSL_CERT*`, `*_proxy`, `*_PROXY`, `LC_*`, `XDG_*`, `HOME`, `LANG`,
  `LANGUAGE`, `SSH_AUTH_SOCK` and `SSH_ASKPASS` from the host's environment and
  sets `GIT_CONFIG_NOSYSTEM=1`, a `GIT_CONFIG_GLOBAL` file in the test directory
  whose `credential.helper` is the helper program's absolute path,
  `GIT_TERMINAL_PROMPT=0`, `HOME` in the test directory, `LC_ALL=C`, which keeps
  git's messages in English for the cases that read them, and
  `GIT_CEILING_DIRECTORIES` as the test directory. Every git command starts in
  that `HOME`, so when `TMPDIR` lies inside a checkout git does not find the
  checkout's repository or read its configuration. `TestGitConfigIsolated`
  checks with `git config --list --show-origin` that every configuration line
  git reads comes from that file.

```
mkdir -p <short directory>
TMPDIR=<short directory> go -C pkg test -count=1 -tags=integration ./credential/delivery/ -run '^(TestGitConfigIsolated|TestGitCloneThroughHelper|TestGitHostsGetTheirOwnCredentials|TestGitPushLargeThroughHelper|TestGitFetchesAudited)$'
```

`sshagent_integration_test.go`, under the `integration` tag, clones a
repository over the signing entry with the host's own tools. The cases are
`TestGitCloneThroughSigningEntry` (an ed25519 key),
`TestGitCloneThroughSigningEntryRSA` (an RSA key, for which `ssh` asks for
flag 4) and `TestSigningEntryAfterDisable` (the key becomes unavailable and then
available again while the same `serve` keeps running). The repository is served
by `pkg/credential/internal/sshtest`. The program the host's `ssh` talks to is
the real `serve`, built by the case with `go build` from the helper package
into its own directory; behind its channel, a unix socket the case listens on,
the case calls `answerAgent` directly with `fakeUses` holding the only copy of
the private key. These cases need no compose backend:

```
mkdir -p <short directory>
TMPDIR=<short directory> go -C pkg test -tags integration ./credential/delivery/ -run '^(TestGitCloneThroughSigningEntry|TestGitCloneThroughSigningEntryRSA|TestSigningEntryAfterDisable)$' -count=1
```

- **What the host needs.** `go`, `git` and an OpenSSH `ssh` on `PATH`, the
  module cache holding what `pkg` needs to build, and an entry for the running
  user in `/etc/passwd`, because `ssh` finds the home directory there and
  `HOME` does not change that. A case that lacks one fails with `t.Fatalf`
  naming it (`the host has no <tool> on PATH, which this test runs` or `the
  running user has no entry in /etc/passwd, which ssh needs`); it never skips.
- **The environment is explicit.** `entryEnv` starts from the process
  environment without `GIT_*`, `SSL_CERT*`, `*_proxy`, `*_PROXY`, `HOME`,
  `SSH_AUTH_SOCK` and `SSH_AGENT_PID`, and adds `GIT_CONFIG_NOSYSTEM=1`,
  `GIT_CONFIG_GLOBAL` naming an empty file in the case's directory, `HOME` set
  to that directory, `GIT_CEILING_DIRECTORIES` set to the directory above it,
  `SSH_AUTH_SOCK` set to the signing entry socket, `GIT_TERMINAL_PROMPT=0` and
  a `GIT_SSH_COMMAND` that runs `ssh -F none` in batch mode with a
  `known_hosts` of the case, strict host key checking, and an `IdentityFile`
  naming a file that does not exist. The last keeps `ssh` away from the default
  keys in the user's home; `IdentitiesOnly=yes` would also keep it from using
  the agent's key. `GIT_CEILING_DIRECTORIES` matters when `TMPDIR` lies inside a
  repository: without it `git` finds that repository from the case's directory
  and reads its `.git/config`. `sshtest` sets the same variable for the git
  processes it starts, and runs them in its own repository root.
- **The case directory is short.** `entryNewDir` makes a directory named `se`
  plus a random suffix directly under `TMPDIR`, because a unix socket path is
  limited to 107 bytes on Linux and 103 on darwin and a plan's `Socket` is at
  most 100 bytes. When a socket path in it would pass 100 bytes the
  case fails, naming the length of `TMPDIR`; point `TMPDIR` at a shorter
  directory. Outside the tests an over-long path does not announce itself:
  `ssh-add` reports `No such file or directory`, a message that does not point
  at the length.
- **No private key on disk.** `expectNoPrivateKey` fails a case in which a file
  in its directory other than the helper program contains `PRIVATE KEY`, an
  environment variable of the clone does, or `SSH_AUTH_SOCK` is anything but
  the signing entry. The key exists only in the memory of the test process.

Lint and format run from inside `pkg`; handed an absolute path from outside the
module, `golangci-lint` prints zero issues without loading the packages:

```
env -C pkg golangci-lint run ./credential/...
env -C pkg golangci-lint fmt --diff ./credential/...
```
