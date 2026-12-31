# pkg/credential/manager

The package behind `credential.Credentials`, `credential.Uses` and
`credential.Authorizer`, and the two authn hooks `authn.MembershipLifecycle`
and `authn.AccountLifecycle`. It keeps credentials, holders, uses, revocations
and authorization sessions in the database. The design is
`docs/design/modules/credential/design-credential.md`; this file records what a
contributor to the package needs and does not restate it. The implementation
status of each part is in the design's implementation status table.

## Boundaries

- **The package imports neither `pkg/sandbox` nor any consumer of the
  capability** (`pkg/credential/delivery`, `pkg/credential/sandbox`,
  `pkg/credential/local`, `pkg/credential/admin`). It reaches a carrier only
  through `credential.Runner`. `deps_test.go` pins this.
- **Everything is unexported except what the root package declares.** The
  `manager` type satisfies the five interfaces named above; callers hold the
  interfaces.
- **The lease uses the database clock; value lifetimes use `m.clock`.** Taking a
  lease and judging whether it has expired are done against the database's
  current time, never against the process clock, so replicas with skewed clocks
  agree. The lifetime of a value and `Support.Now` read `m.clock`. Every time
  column is stored as integer milliseconds, and `statements.Now` yields the
  expression for the current millisecond on each dialect.
- **Seven tables.** `credential_credentials`, `credential_holders`,
  `credential_uses`, `credential_revocations`, `credential_reclaims` and
  `credential_auth_sessions` are tenant-scoped and embed `tenant.Model`;
  `credential_roots` is not, and its single row is pinned by a check constraint.
  The migrations live in `migrations/sqlite` and `migrations/postgres`, one file
  per dialect, embedded as `migrations`.
- **Secret columns are encrypted.** The credential's `fields`, `value` and
  `snapshot`, a use's `params` and `value`, a revocation's `state` and `value`,
  and an authorization session's `verifier`, `device_code` and `user_code` use
  `gorm:"serializer:encrypted"`. An encrypted column is NOT NULL and an empty
  string means none; an encoded empty collection is not an empty string. A
  column that fails to decode is an internal error and wraps no sentinel.
- **A view carries no secret.** `credentialRow.view` reads no encrypted column,
  and `authSessionRow.view` leaves `State` and `URL` empty: the table keeps only
  the digest of `state`, and no authorization address.
- **The methods answer internal errors that wrap no sentinel unless the design
  names one.** `tenantOf` answers an error wrapping `credential.ErrNotFound`
  when the context carries no tenant.

## Structure

| File | Holds |
|---|---|
| `doc.go` | the package comment |
| `manager.go` | `manager`, `deps`, `newManager`, the interface assertions and `background`, which pins the signatures of the loop bodies `renewRound`, `scanRound` and `reconcileMembers`, of `registerGauges` and of `subscribeMembers` |
| `seams.go` | `tunables`, `config`, `provider`, `kindConfig`, the internal interfaces below, `renewTarget`, `renewMode`, `revokeSelector`, `deleteMode` |
| `kinds.go` | `newKindRegistry`, `enabledKinds` and the `kinds` implementation |
| `metrics.go` | `instruments`, `newInstruments`, `recordRenewal`, `recordRefresh`, `recordSignature`, the metric names |
| `shared.go` | `tenantOf`; `transact`, through which every transaction of the package opens, with the collector behind `registerCommitAction` that runs the functions `changes.afterCommit` registered once the transaction commits and drops them on a rollback; `writeAudit`, which writes one audit row, after the commit when given a transaction and at once when not, with `recordAudit`, `auditEntry` and the constants of the audit actions; `validAgentName`, which says whether a name is a legal ssh-agent entry name |
| `models.go` | the row types, their views, the column encoding, `migrations` |
| `statements.go` | `statements`, `statementsFor` |
| `signing.go` | `Keys`, `Sign` and what the built-in signing kinds share |
| `signing_audit.go` | the outcomes and detail keys of a signature, and its counting and audit |
| `kind_sshkey.go`, `kind_sshagent.go` | the `Signer` of the built-in `ssh-key` and `ssh-agent` kinds |
| `members.go` | the `authn.MembershipLifecycle` and `authn.AccountLifecycle` hooks `MembershipRemoved`, `AccountCreated` and `AccountDeleted`, with the purge routines they share: `memberPurge`, `memberPurgePersonal`, `memberEnterTenant`, `memberTenantsOf` |
| `markers.go` | `AccountDisabled` and `AccountEnabled`, with the marker function `memberMark` and its `memberMarks` that sets or clears `account_disabled` and `membership_suspended` |
| `members_events.go` | `subscribeMembers`, which subscribes to `authn.membership.changed`, `authn.account.status-changed` and `authn.account.deleted`, with the handlers `onMembershipChanged`, `onAccountStatusChanged` and `onAccountDeleted` |
| `reconcile.go` | `reconcileMembers`, the periodic reconciliation of the credentials against the memberships and accounts |
| `stub*.go` | placeholder implementations that answer `errNotImplemented`, which wraps no sentinel, apart from these: `registerGauges` registers nothing and answers a nil registration and nil; the placeholder `changes.afterCommit` registers on the collector of `transact`, as the real seam does; `newProviderClients` builds an empty provider table and a public client whose every request fails with `errNotImplemented`; the placeholder OAuth renewer's `PerHolder` is false; the placeholder directory store's `rootMounted` is false; the constructors return the placeholders |

`newManager` builds the struct, builds the three built-in implementations
(`newOAuthRenewer`, `newSSHKeySigner`, `newSSHAgentSigner`), then the kind
registry, then the seams `newRenewer`, `newRevoker`, `newChanges`,
`newDirStore` and `newDeleter`. Each constructor takes the `*manager` and
returns without an error; an implementation reaches other seams and
dependencies through that pointer when it is called, not when it is built, so a
test double swapped in after construction takes effect. An unknown dialect and
two modules declaring the same kind answer an error.

The internal interfaces, each declared in `seams.go`:

- `tunables`: reads the runtime settings.
- `renewer`: the only entry to renew, issue and refresh a value; it enters the
  tenant through `tenant.Catalog` first.
- `revoker`: revokes the rows of the revocation table marked as to be revoked
  and selected by a `revokeSelector`.
- `changes`: `bump` advances the change sequence of holders, `stage` stages an
  event in the caller's transaction (or registers it for after the commit when
  there is no outbox), and `afterCommit` runs a function once the transaction
  committed. `afterCommit` answers an internal error on a transaction that
  `manager.transact` did not open; the caller returns it from the transaction
  function, which rolls the transaction back.
- `dirStore`: creates, ensures, clears, removes and refreshes the directory of a
  directory credential, and reports whether the root is mounted.
- `deleter`: `deleteCredential` can be run again and continues what an earlier
  run left unfinished.
- `kinds`: `lookup`, `list`, `unavailable`, `support` and `providerClient`.

The loop bodies `renewRound`, `scanRound` and `reconcileMembers` and the gauge
callbacks `registerGauges` are methods and functions of the manager, not
seams.

## Members and accounts

The hooks, the event subscription and `reconcileMembers` share one set of
routines: `memberPurge` and `memberPurgePersonal` remove, `memberMark` marks.
An event only hurries a decision along; the reconciliation is what makes it
hold, so a purge or a marker a hook or an event missed is made up by the next
round.

- **Purge and mark re-read before they write.** Both read the tenant through
  `TxCatalog.GetTx`, not through `Catalog.Enter`, whose roster may predate a
  deletion: a tenant the table does not hold or holds as deleted is skipped, a
  disabled one is entered through `EnterRegistered` and handled. Before a purge
  the subscription and `reconcileMembers` read the membership again with
  `Memberships.Membership`; the hooks do not, since they are called once the
  membership is gone.
- **Credential rows are locked first.** The transactions of `memberMark` and
  `memberPurgePersonal` lock the credential rows in id order with
  `statements.Lock` before they read or delete use rows, so that a concurrent
  `Hold` neither slips past them nor deadlocks with them.
- **Read the membership with `Membership`, never `IsMember`.** `IsMember`
  answers false for a suspended member as it does for none, and a purge on that
  answer would delete the credentials of a suspended member.
- **A personal tenant is purged without reading its status.** `memberPurgePersonal`
  enters through `EnterRegistered`, answers nil when the roster has no such
  tenant, hands every credential, the tenant's own included, to the deleter in
  `deletePersonal` mode, and then deletes the use rows of the credentials no
  longer there.
- **Subjects of the static credential table are skipped.** A subject for which
  `AccountID.IsStatic` holds has no membership row, so a missing membership is
  no reason to purge it.
- **The subscription takes `authn.account.deleted` as well, which the design
  does not name.** The design says an event subscription makes up for a hook
  that did not run and does not list this event. The account module publishes
  `authn.account.deleted`, and only that, when it deletes an account
  (`pkg/authn/account/lifecycle.go`); `authn.account.status-changed` is
  published for a disable and an enable only, although its payload can say
  `deleted` in `To`. Without the third subscription a deletion whose
  `AccountDeleted` hook did not run would wait for the next `reconcileMembers`
  round. `onAccountStatusChanged` still treats `ErrAccountNotFound` and a
  `deleted` status as a deletion. Of `authn.membership.changed` only `removed`,
  `suspended` and `resumed` are acted on.
- **`reconcileMembers` does nothing without both `authn.Accounts` and
  `authn.Memberships`.** Its pairs and personal tenants are read a page at a
  time, keyed on the last row of the page. A state it cannot read is logged with
  the identifiers only and the pair is left as it is.

## Kinds

The registry holds the kinds the enabled modules declared as
`core.Resource[credential.Kind]`. `enabledKinds` drops the kinds of a module
reported as not enabled. `lookup` and `list` fill in the implementation of the
three built-in names `oauth`, `ssh-key` and `ssh-agent` when they are called:
the resources declare no implementation, and `lookup` replaces the `Renewer` or
`Signer` with `m.oauth`, `m.sshKey` or `m.sshAgent`. A test that swaps one of
those fields after construction is therefore seen.

`support(ctx, kind, tenant, provider)` builds the `credential.Support` in one
place so that no caller picks a client itself. `HTTP` is the default client,
which reaches only public addresses, when `provider` is empty, and
`providerClient(provider)` otherwise; a provider that is not configured gets a
client that fails every request, never nil. `Config` and `ConfigList` walk
`config.kinds[kind].tree` by the dot-separated segments of the key: `Config`
accepts only a string leaf and `ConfigList` only a list of strings, and
everything else, including a missing key, answers false.

`unavailable` follows the order in the design: disabled, account disabled,
membership suspended, kind missing, then provider missing. A signing kind also
asks `Signer.Available` through `support`.

## Signing

`Keys` and `Sign` judge on every call, in this order: the tenant of the
context (`ErrNotFound` without one); the holder's use of the alias
(`ErrNotFound` when there is none); the credential the use names
(`ErrUnavailable` with the reason `deleted` when the use is marked deleted or
the row is gone, `ErrInvalidUse` when it is not a signing credential); whether
it can sign now (the tenant deleted or disabled, through `tenant.Catalog`, the
row being deleted, then `kinds.unavailable`, which asks `Signer.Available`);
and finally the kind's `Signer`, with the decoded fields and the `Support` of
`kinds.support`. A sentinel the `Signer` answers passes through; any other
error becomes an internal error that wraps nothing. `Sign` is split where a
signing credential is known: `signingResolve` runs before that point and
`signingSign` after it, and only what follows it is counted and audited.

`signing.go` also holds what the built-in kinds share. `signingCheckFlags`
accepts no flags, `SSH_AGENT_RSA_SHA2_256` and `SSH_AGENT_RSA_SHA2_512`, and
nothing else, a combination included. `signingFingerprint` is the `SHA256:`
fingerprint of the raw wire bytes; it parses nothing, so bytes that are not a
key have one too.

`signing_audit.go` adds one to `credential.signatures` (labels `kind` and
`outcome`) and writes one `credential.manager.signature.made` row through
`writeAudit` for every `Sign` that reached a signing credential, whatever it
answered. The outcome is `ok`, `unavailable`, `unknown-key`, `upstream` or
`failed`, classified from the error. The credential's ID goes into
`auditEntry.CredentialID`; the detail holds `holder_kind`, `holder_id`,
`key_fingerprint`, `result` and, when the request carries a host key,
`host_key_fingerprint`. No detail key may be one the audit module masks
(`password`, `secret`, `token`, `credential`, `authorization`) or reserves
(`session`, `impersonation_scope`); `TestSignAuditKeyNames` pins this. A row
never carries the data to sign, the signature or key material.

`ssh-key`: `Available` only checks that `private_key` is present and never
decodes it. `Get` and `List` call it for every row, and decoding a
passphrase-protected key costs a key derivation each time. `Keys` and `Sign`
decode the key on every call and keep nothing. An error names the category of
the failure and neither wraps nor quotes the x/crypto error.

`ssh-agent`: the credential names an agent declared under
`kinds.ssh-agent.agents.<name>`, whose `socket` is read through
`Support.Config` and whose `tenants` through `Support.ConfigList`.
`validAgentName` refuses a name with a dot, which those dotted keys cannot
reach. `Check` and `Available` read the fields and the configuration only and
never connect. `Keys` and `Sign` repeat the name and tenant check, then open a
connection for that one call and close it afterwards; nothing is kept between
calls and nothing is retried. The caller's context and `sshAgentTimeout` bound
the connection. `Sign` lists the agent's keys before it asks for a signature:
an agent answers a missing key and any other failure with the same generic
failure, so the list is the only way to tell `ErrUnknownKey` from
`ErrUpstream`. A key the `fingerprints` field leaves out counts as missing. An
error names the agent, never the socket path.

The `ssh-agent` cases run a host agent from
`pkg/credential/internal/agenttest`, and the manager-level ones build the
manager with `withRealConstructors("newSSHAgentSigner")`, the `ssh-agent` kind
declared and a `config` whose `kinds` entry carries the agents subtree. A unix
socket path is limited to about 108 bytes, which `t.TempDir()` under a long
`TMPDIR` exceeds. `sshAgentTestDir` therefore creates a short-named directory
with `os.MkdirTemp("", "ag")` directly under `TMPDIR`, and fails the case,
naming the length of `TMPDIR`, when a socket path in it would pass 100 bytes;
run these cases with `TMPDIR` set to a short directory. Outside the tests an
over-long path does not announce itself: `ssh-add` reports
`No such file or directory`.

## Tests

A case that needs the seams builds its manager with
`newTestManager(t, engine, ...option)` from `fakes_test.go`. It opens a real
database for the engine, SQLite by default, builds the manager through
`newManager` and swaps each seam for a double (`fakeRenewer`, `fakeRevoker`,
`fakeChanges`, `fakeDirStore`, `fakeDeleter`); `oauth`, `ssh-key` and
`ssh-agent` get scripted test implementations. `fakeTunables`, `fakeRunner` and
`fakeListener` are the doubles of the other dependencies, and `auditSink` is the
audit double: it records every entry it is given and answers its `err`, and a
case asserts the audit rows a change wrote through `taken` and `forAction`.
`fakeTunables` answers the values set on it. Every other double except
`auditSink` has one function field and one call record per method and answers
zero values and nil when not scripted, apart from `fakeChanges.afterCommit`,
which then refuses a transaction `transact` did not open. All of them may be
called concurrently. An option keeps a real constructor, chosen by the
constructor's name, or sets `config`, `tunables`, the kinds, the clock
(`clocktest.New`), the `Runner`, a `Listener`, the outbox and the audit.

`testkinds_test.go` holds the test kinds: a renewer kind with a shared value, a
renewer kind that issues per holder, a renewer kind whose result is scripted
(success, `ErrRejected`, `ErrBadParams`, a transient failure), a `DirKind` and
a `Signer`, each recording its calls. Tests and doubles go only through the
seam interfaces and never name a placeholder type.

`helpers_test.go` holds the list of engines the shared cases run against and
the fixture that opens a migrated database with an encryption key and the
tenant filter installed. Rows a case writes or reads directly go through a
context from `tenant.CrossTenant` or one that entered a tenant;
`helpers_integration_test.go` adds the PostgreSQL engine under the
`integration` tag.

Run the touched tests of this package, not the whole module:

```sh
go -C pkg test ./credential/manager/ -run '<TestName>' -count=1
```

The PostgreSQL cases take a database of their own on the server the compose
stack at the repository root starts, through `pkg/internal/pgpool/pgtest`.
`make deps-up` allocates free loopback ports for this checkout and records them
in `.cache/test-backends.env`, so the server is usually not at
`127.0.0.1:5432`. A direct `go test` therefore exports the addresses first:

```sh
make deps-up
set -a; eval "$(python3 tools/backends.py env --state .cache/test-backends.env)"; set +a
go -C pkg test -tags integration ./credential/manager/ -run '<TestName>' -count=1
```

`SPEED_TEST_PG_ADDR` from that output names the server; without it the cases
look for `127.0.0.1:5432`. An integration run that cannot reach the server
fails; it never skips.

Waits in a test go through `coretest.Scale`, which reads `GATE_TIME_SCALE`.
