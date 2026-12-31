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
- **Time decisions use the database clock.** A lease or a retry is judged
  against the database's current time, never against the process clock, so
  replicas with skewed clocks agree. Time columns are integer milliseconds, and
  `statements.Now` yields the expression for the current millisecond on each
  dialect.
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
| `metrics.go` | `instruments`, `recordDelivery`, `recordHelperRequest` |
| `audit.go` | the `answerAudit` implementation and the audit vocabulary |
| `shared.go` | `tenantOf`, `readPlan` |
| `module.go`, `config.go`, `settings.go`, `messages.go`, `start.go` | the module descriptor, the `helper` configuration, the settings, their texts and the start and stop sequence |
| `locales/` | the zh-CN and en-US texts, which must carry the same keys |
| `stub*.go` | the implementations a method or seam answers with until its own work exists, each with a test of the same name |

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
- `converger`: `converge`, the single entry of convergence.
- `leaser` and `heldLease`: `acquire` takes the environment lease and
  `heldLease` holds it; `heldLease` has `leaseContext`, `check` and `release`.
  `errLeaseLost` tells a write inside the lease to give up.
- `holderQueue`: `push` and `drain`, the environments waiting for a background
  convergence, one entry per environment.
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

`helpers_test.go` holds the list of engines the shared cases run against and
the database opener; `helpers_integration_test.go` adds the PostgreSQL engine
under the `integration` tag.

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

Lint and format run from inside `pkg`; handed an absolute path from outside the
module, `golangci-lint` prints zero issues without loading the packages:

```
env -C pkg golangci-lint run ./credential/...
env -C pkg golangci-lint fmt --diff ./credential/...
```
