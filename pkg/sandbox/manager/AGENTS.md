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
- **Sensitive columns are encrypted.** `sandboxes.env`,
  `sandbox_commands.argv` and `sandbox_commands.dir` use
  `gorm:"serializer:encrypted"`. A column that fails to decode is an internal
  error and wraps no sentinel.

## Structure

| File | Holds |
|---|---|
| `manager.go` | `manager`, `deps`, `newManager` |
| `seams.go` | the internal interfaces below, `config`, `sandboxRef`, `leaseMode`, `errIdempotencyTaken`, `frame`, `supervisorCall` |
| `metrics.go` | `instruments`, `newInstruments`, `outcomeOf`, `recordOperation`, `recordRuntime`, `recordCommandsFinished` |
| `shared.go` | `tenantOf`, `cleanupContext`, `pageOf`, `runtimeErr` |
| `models.go` | the row types, their views and the column encoding, `migrations` |
| `statements.go` | `statements`, `statementsFor`, `finishCommands` |
| `images.go` | `normalizeImage`, `imagePolicy`, `parseImagePolicy` |
| `stub.go` | `errNotImplemented` |
| `stub_lifecycle.go` | the `Create`, `Get`, `List`, `Suspend` and `Resume` methods |
| `stub_commands.go` | the `Run`, `Command`, `Commands`, `Cancel`, `Resize` and `DiscardOutput` methods, `newCommandRefresher`, `newSupervisorCaller` |
| `stub_io.go` | the `WriteInput`, `Output`, `WriteFile` and `ReadFile` methods |
| `stub_lease.go` | the `Destroy` method, `newLeaser`, `newSlotKeeper`, `newDestroyer` |
| `stub_reconcile.go` | `reconcileState`, `reconcileOnce`, `registerGauges` |

The `stub*.go` files hold placeholder bodies that answer `errNotImplemented`,
one file per area.

`newManager` builds the struct and wires the five seams through
`newLeaser`, `newSlotKeeper`, `newDestroyer`, `newCommandRefresher` and
`newSupervisorCaller`. Each constructor takes the `*manager` and returns an
interface without an error; an implementation reaches other seams and
dependencies through that pointer when it is called, not when it is built, so a
test double swapped in after construction takes effect.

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

`config` carries the decoded and validated configuration: the image policy,
`AllowRoot`, `ReconcileInterval`, and the supervisor file contents and digests
keyed by `GOARCH`. `imagePolicy` is built by `parseImagePolicy` and queried with
`allows`.

## Tests

A case that needs the seams builds its manager with
`newTestManager(t, engine, ...option)` from `fakes_test.go`. It opens a real
database for the engine, SQLite by default, and installs the doubles declared
there for each seam (`fakeRuntime`, `fakeTunables`, `fakeLeaser`, `fakeSlots`,
`fakeDestroyer`, `fakeRefresher`, `fakeCaller`); an option puts a real
implementation back. A case that checks rows, statements or codecs opens the
database itself with `openSandboxDatabase`, and a pure case such as the image
policy or the metrics opens none.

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
