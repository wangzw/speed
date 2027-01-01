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
- **The lease and the authorization session use the database clock; everything
  else uses `m.clock`.** Taking, releasing and clearing a lease and judging
  whether it is still held, and writing, claiming, reading and purging an
  authorization session by its expiry, are done against the database's current
  time, never against the process clock, so replicas with skewed clocks agree.
  A foreground renewal waiting for another holder's lease pauses in real time
  between rereads and gives up after renew-timeout on `m.clock`. The issue and
  expiry instants of a value, the renew-before ratio, `next_attempt_at` and the
  backoff, idleness, the expiry notice and deadline, and `Support.Now` read
  `m.clock`: a renewer stamps a value through `Support.Now`, so the instants it
  returns and the judgments made on them share one clock.
  Every time column is stored as integer milliseconds, and `statements.Now`
  yields the expression for the current millisecond on each dialect.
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
| `providers.go` | `newProviderClients`, which builds one restricted outbound client per configured provider and the public-only client, each verifying against `config.rootCAs` (set only by tests; nil means the system roots) and wrapped in `observability.Transport`; `checkProviderAddresses`, which judges a provider's configured addresses with `egress.PermittedBy` before any connection |
| `auth.go` | `Begin`, `Session`, `Cancel` and `Providers`, the request checks they share, and `provider.authConfig`, which builds the `oauth2.Config` of a provider |
| `auth_store.go` | the session reads and writes `auth.go` and `auth_complete.go` share, the credential count of an owner and the identifier check |
| `auth_complete.go` | `Complete` and `Poll`: the claim, the token exchange or the single device poll, the classification of a provider's failure, the account read and the transaction that stores a new credential or writes a reauthorization back |
| `oauth.go` | `newOAuthRenewer`, the `credential.Renewer` of the built-in `oauth` kind, with the keys of its original state and shared value |
| `metrics.go` | `instruments`, `newInstruments`, `recordRenewal`, `recordRefresh`, `recordSignature`, the metric names |
| `shared.go` | `tenantOf`; `transact`, through which every transaction of the package opens, with the collector behind `registerCommitAction` that runs the functions `changes.afterCommit` registered once the transaction commits and drops them on a rollback; `writeAudit`, which writes one audit row, after the commit when given a transaction and at once when not, with `recordAudit`, `auditEntry` and the constants of the audit actions; `validAgentName`, which says whether a name is a legal ssh-agent entry name; `stopLevel`, which gives the level of a failure, Debug once its context is canceled |
| `models.go` | the row types, their views, the column encoding, `migrations` |
| `statements.go` | `statements`, `statementsFor` |
| `signing.go` | `Keys`, `Sign` and what the built-in signing kinds share |
| `signing_audit.go` | the outcomes and detail keys of a signature, and its counting and audit |
| `kind_sshkey.go`, `kind_sshagent.go` | the `Signer` of the built-in `ssh-key` and `ssh-agent` kinds |
| `members.go` | the `authn.MembershipLifecycle` and `authn.AccountLifecycle` hooks `MembershipRemoved`, `AccountCreated` and `AccountDeleted`, with the purge routines they share: `memberPurge`, `memberPurgePersonal`, `memberEnterTenant`, `memberTenantsOf` |
| `markers.go` | `AccountDisabled` and `AccountEnabled`, with the marker function `memberMark` and its `memberMarks` that sets or clears `account_disabled` and `membership_suspended` |
| `members_events.go` | `subscribeMembers`, which subscribes to `authn.membership.changed`, `authn.account.status-changed` and `authn.account.deleted`, with the handlers `onMembershipChanged`, `onAccountStatusChanged` and `onAccountDeleted` |
| `reconcile.go` | `reconcileMembers`, the periodic reconciliation of the credentials against the memberships and accounts |
| `changes.go` | `newChanges` and the `changes` implementation |
| `statements_uses.go` | the raw statements and conditions of `changes` and of `Uses` |
| `uses_*.go` | the first eight methods of `credential.Uses`, one file or pair of methods each, with their helpers prefixed by the file's name; see Uses below |
| `credentials.go` | what the `Credentials` methods share: reading a credential row with or without its lock, the checks of a name, a description, a given ID and an original, the sentinel pass-through and the view |
| `create.go` | `Create` |
| `query.go` | `Get`, `List`, `Kinds`, `Holders` |
| `modify.go` | `Update`, `Disable`, `Enable`, `credentialLockLive` and `credentialFail` |
| `withdraw.go` | `credentialWithdraw`, which takes back the values a credential issued to its holders and marks its revocation rows, with the holder list, the use-lease clearing, the withdrawn event and the after-commit call of the revoker |
| `replace.go` | `Replace` |
| `delete.go` | `Delete` and the `deleter` implementation, `newDeleter` |
| `renew.go` | `newRenewer` and the `renewer` implementation: the entry, the judgment whether a value is due (`renewDue`, `renewRatio`), the backoff check and the call to the renewer or `dirStore.refresh` under the timeout |
| `renew_lease.go` | taking, rereading, waiting for and releasing the renewal lease, against `statements.Now` |
| `renew_commit.go` | committing a renewal's result or failure, the backoff constants and `renewBackoff`, the invalidation shared with the round, the events, audit rows and metrics of a renewal |
| `revoke.go` | `newRevoker` and the `revoker` implementation |
| `round.go` | `renewRound`, one round of the renewal loop, and `renewRoundLimit` |
| `gauges.go` | `registerGauges` and `gaugeReadTimeout` |

`newManager` builds the struct, builds the three built-in implementations
(`newOAuthRenewer`, `newSSHKeySigner`, `newSSHAgentSigner`), then the kind
registry, then the seams `newRenewer`, `newRevoker`, `newChanges`,
`newDirStore` and `newDeleter`. Each constructor takes the `*manager` and
returns without an error; an implementation reaches other seams and
dependencies through that pointer when it is called, not when it is built, so a
test double swapped in after construction takes effect. A missing
`deps.BlindIndex`, an unknown dialect and two modules declaring the same kind
answer an error; the module passes `db.Database.BlindIndex`.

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
- **A handler that fails logs and returns its error.** `memberHandler` logs it
  at Warn, at Debug once the delivery context is canceled as the event bus's
  Stop cancels it (`stopLevel`), and hands it back to the dispatcher; a passed
  deadline, or a cancellation error under a live context, stays a Warn
  (`TestACancelledMemberEventFailureIsLoggedAtDebug`).
- **`reconcileMembers` does nothing without both `authn.Accounts` and
  `authn.Memberships`.** Its pairs and personal tenants are read a page at a
  time, keyed on the last row of the page. A state it cannot read is logged with
  the identifiers only and the pair is left as it is.

## Renewal and revocation

`renewer.renew` is called on every read of a value. It judges first, read-only:
a value that is not due, or whose backoff runs while the last value has not
expired, takes no lease and writes nothing. It answers nil when it did its work
or found none to do, including a credential that became invalid because the
renewer rejected it; the caller rereads the row. In the foreground it answers
`credential.ErrUpstream` or `credential.ErrBadParams`, as the last failure
was, only when the backoff runs or the call failed and there is no unexpired
value, and `credential.ErrUpstream` when it waited `renew-timeout` for another
replica's lease without getting an unexpired value; a directory credential
answers nil there. In the background it
answers internal errors only; a failure is left on the row's failure columns
and in the log, except one that comes once the round's context is canceled,
which `commitStopped` takes: it releases the lease, counts the renewal as
`canceled` and writes nothing else. `refreshSettle` makes the same judgment
for the outcome of a background directory refresh. The judgment reads
`ctx.Err()`, never the error the renewer answered, and a passed deadline is
not a stop.

`revoker.revokeMarked` takes a selector that names exactly one of a credential
and a holder, and answers `errRevokeSelector` otherwise. A third party's failure
is not an error it answers: the row counts the attempt and backs off, and is
dropped with an Error line at `revoke-attempts`. A failure once its context is
canceled, by the stop or by a caller of `Hold` or `Release`, leaves the row as
it is and logs at Debug. It answers internal errors
only, so a caller runs it after its commit and logs what it answers.

The backoff of renewals and revocations is `renewBackoffFirst`, doubled by
`renewBackoffFactor` up to `renewBackoffMax`, in `renew_commit.go`. These, the
per-round cap `renewRoundLimit` and `gaugeReadTimeout` are constants, not
settings.

`renewRound` reads the rows of each sort across tenants with a coarse SQL cut
that selects only the columns it judges, never the encrypted params or value,
and judges the rest in Go with the same functions the entry uses. It reads page
by page in key order until it has `renewRoundLimit` rows of the sort to handle
or the rows run out; a row it skips does not count. It reads each tenant's
status once per round: a deleted tenant, or one missing from the roster, is
skipped whole; a disabled tenant gets no renewal and no expiry check, while
revocations, deletions and the purge of authorization sessions go on. It then
handles one tenant at a time. Within a
tenant the round renews the due values in the background, then revokes the
due rows marked must-revoke whether or not their value has expired, since such
a row carries the old state, then deletes the unmarked rows whose value has
expired; a marked row is deleted by the revoker once its revocation succeeds.
It then carries on unfinished deletions with `deleteRequestedForce`, checks the
deadlines of valid credentials not being deleted, and purges the expired
authorization sessions. A row that fails is logged at Error, or at Debug once
`ctx` is canceled or when a step finds its credential already deleted by
another path, and the round goes on; the round answers an error only when it
cannot read its rows or `ctx` ends.

`registerGauges` counts the rows of every tenant afresh at each collection and
keeps nothing on the manager. The value and directory credentials are counted
in groups, with the reason they cannot be handed out worked out from the
group's columns through `kinds.unavailable`; the signing credentials go through
`kinds.unavailable` one by one, since their `Signer` decides. Pending
revocations are the rows marked must-revoke. A collection whose reads fail
observes none of the three gauges and logs a Debug line.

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
`auditEntry.CredentialID`, and the holder as `kind:id` into `auditEntry.Object`,
the same form as the object of the delivery module's answer row; no other
manager row sets an object. The detail holds `holder_kind`, `holder_id`,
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

## Uses

The first eight methods of `credential.Uses` live in `uses_validate.go`
(the checks and the permission `Hold` and `Preview` share), `uses_hold.go`
(`Hold`), `uses_situation.go` (the situation of a use, which `Value`,
`Snapshot`, `Directory` and `Preview` share; it reads rows and writes
nothing), `uses_value.go` (`Value`, `Refresh`), `uses_snapshot.go`
(`Snapshot`), `uses_directory.go` (`Directory`, `Preview`),
`uses_release.go` (`Release`) and `uses_sequences.go` (`Sequences`).
`Keys` and `Sign` are not among them.

- **What follows a commit runs through `transact`.** `changes.bump` and,
  without an outbox, `changes.stage` register on the collector of the
  transaction `transact` opened; `bump` calls every `Listener` once per
  bumped holder after the commit, on a context without the caller's
  cancellation that carries the tenant. A rolled-back transaction calls
  nothing.
- **The sequence.** `Hold` raises it on every call, the same set again
  included. For the holders that use a credential it rises with a renewal's
  commit; with `Replace` and a new authorization; with a change to the
  credential's own state (disabled, account disabled, membership suspended,
  and their removal); with the credential becoming invalid and valid again;
  with a change to a directory credential's state; and with `Delete` marking
  the credential deleting. These follow the design's rule that every write
  changing what a holder can get raises the sequence, and
  `docs/design/modules/credential/design-credential.md` settles any case not
  listed here. A kind or provider going missing, a tenant being disabled,
  marking a value handed out and `Release` raise nothing.
- **Write transactions lock in one order**: credential rows by ascending ID,
  then holder rows, which carry the change sequence, then use rows, then the
  rest. The ID order comes from the locking statement's `ORDER BY id`, never
  from sorting in Go; on PostgreSQL the credential rows are locked with
  `statements.Lock`, and another order can deadlock there. That rule is about
  credential rows. A transaction that locks several holder rows does so only
  through `changes.bump`, in the byte order of (kind, ID), which it sorts in Go
  after dropping repeats; `Hold` and `Release` lock their own single holder row
  by primary key. A holder row whose sequence rises is locked before its use
  rows are written. `Release` then locks that holder's use rows and only reads
  the credential rows. The renewal commit follows this order.
- **`Value` and `Refresh` call `renewer.renew` every time** for a valid value
  credential, after committing `requested_at` from `m.clock`; whether a
  renewal is due is the renewer's judgment. A static credential's value is
  its `fields`, which never expire, and carries the credential's version.
  An `ErrUnavailable` error names the `credential.Reason` and nothing else.
- **`params_digest` is the database's blind index** of the encoded params,
  through `deps.BlindIndex`, never an unkeyed hash: the params are encrypted
  and an unkeyed digest could be reversed by enumeration.
- **`Hold` in a deleted tenant answers `ErrNotFound`** before it writes
  anything; a disabled tenant holds as usual. `Release` in a deleted tenant
  answers nil and leaves the rows where they are.
- **`Snapshot` reads the reason of a valid value use without a value from
  the row the renewal records its failure on**: the use row for a kind that
  issues per holder, the credential row for a shared value.
- **`Release` moves only the values issued to the holder** into the
  revocations table; a shared value stays on the credential row. The
  revoker is called after the commit and its failure is logged, as after
  `Hold`.
- **A `Sequences` cursor is opaque.** It encodes the tenant and the ID of the
  page's last row; callers keep it and never build one. The scope comes from
  the context through the tenant filter: a tenant reads that tenant, a
  cross-tenant context reads every tenant, and a context that is neither
  answers `ErrNotFound`. A limit that is not positive and a cursor that does
  not decode answer `ErrInvalidUse`.

## Credentials

- **A credential being deleted is invisible to every method but `Delete`.**
  `Get`, `List`, `Holders`, `Update`, `Disable`, `Enable` and `Replace` answer
  `credential.ErrNotFound` for a row whose `deleting` is set; its name stays
  taken until the row is gone.
- **A kind without a renewer writes no revocation row.** Withdrawing such a
  credential's values on `Disable`, `Replace` or a deletion moves nothing; the
  rows already in the table are still marked to be revoked.
- **Writes lock in one order.** A transaction that writes several kinds of row
  locks the credential row first, then the holder rows (`changes.bump`), then
  the use rows, then the rest.
- **`deleteCredential` is re-entrant.** It runs four steps: mark the row
  `deleting` (clearing the use leases, withdrawing the values, bumping the
  holders, deleting the authorization sessions that target it and staging
  `credential.EventCredentialWithdrawn` when a holder is affected) in one
  transaction; revoke the marked values and hand the original and the shared
  value to `Renewer.Discard`; record a directory credential for reclaim and
  clear its directory; delete the rows in one transaction. A later call
  repeats what is left. The first step runs only while `deleting` is still
  false, so the sequences, the event and the removed audit row come once
  per credential, and
  only `deleteRequested` on a row not yet `deleting` answers
  `credential.ErrInUse`; on a row already `deleting` every mode finishes the
  deletion. A missing credential answers `credential.ErrNotFound` in the two
  requested modes and nil in `deleteHook` and `deletePersonal`.
- **`deleteCredential` takes the tenant from its argument.** Its statements
  name `tenant_id` and run under `tenant.CrossTenant`; it does not read the
  tenant of the context and does not `Enter` one, so the renewal loop and the
  member hooks call it from any context. The hooks hand it the context they
  got from entering the tenant the credential is in, so that its removed audit
  row is written under that tenant.
- **Revocation and discard are tried once per call.** A failure of either is
  logged at `Warn` and does not stop the deletion; the revocation rows go
  with the credential. A deletion resumed after the second step calls
  `Discard` again, since no column records that it ran, so an implementation
  of `Discard` must tolerate a repeated call.
- **A directory is cleared, not removed, unless the mode is
  `deletePersonal`.** Clearing failures are logged and left to the directory
  scan, which reclaims the recorded directories; `deletePersonal` removes the
  directory at once and drops the reclaim row when the removal succeeded.
- **`deleteHook` and `deletePersonal` write the
  `credential.manager.credential.removed` audit row**, after the transaction
  that marks the row `deleting` commits and under the identity of the
  caller's context. The mode that marks the row decides: a hook deletion
  resumed in `deleteRequestedForce` keeps its row, and a hook or personal
  deletion that finishes what `Delete` started writes none. A deletion
  through `Delete` writes none.

## Directory credentials

`newDirStore` builds `dirKeeper`, the `dirStore` over `config.directoryRoot`.

| File | Holds |
|---|---|
| `dir.go` | `dirHandle`, the `credential.Dir` a kind receives, and `openDir` |
| `root.go` | `rootGuard`, which judges whether the root is mounted |
| `dirstore.go` | `dirKeeper` and its `create`, `ensure`, `clear`, `remove` and `rootMounted` |
| `snapshot.go` | collecting a directory's content and its digest |
| `inspect.go` | `inspectCredential`, the one place a directory's content becomes the row's state, snapshot, digest and events |
| `refresh.go` | `refreshDirectory`, behind `dirStore.refresh` |
| `reclaim.go` | `reclaimRound`, which works off `credential_reclaims` |
| `scan.go` | `scanRound` and the gate that runs one inspection of a credential at a time |
| `watch.go` | the fsnotify watcher and `dirKeeper.Close` |

**Layout.** The directory of a credential is
`<directory-root>/<tenant>/<credential>`; every level the package creates has
permissions `0700` and belongs to the process's uid. A tenant or credential
identifier that is empty, holds a separator or NUL, or starts with a dot does
not name a directory, so nothing the package names collides with the marker
file or with a rebuild's temporary directory, `<tenant>/.rebuild-<random>`.

**The marker.** `.credential-root`, directly under the root, `0600`, holds the
marker of the single `credential_roots` row. `rootMounted` judges afresh on
every call and keeps no verdict: on a table without a row it inserts one with
a new marker, and while the row says the marker is not written it writes the
file and records that; once it is recorded, a file that is missing or holds
another marker means the root is not mounted. A root or a table that cannot be
read is not mounted and changes no row. It answers false without a configured
root and on Windows. The Warn is written when a root judged mounted is not,
and the Info when a root judged not mounted is again, not on every call; a
first verdict of not mounted writes neither.

**Paths.** A kind reaches a directory only through `dirHandle`, which goes
through `pkg/credential/internal/nofollow` and names paths relative to the
directory in its errors. The package itself uses the standard library for what
`nofollow` lacks: `os.Rename` moves a rebuilt directory into place, and
`clear` empties through an `os.Root` opened on the credential directory, which
resolves nothing outside it and restores `0700` on a directory a tool made
unreadable before it removes it.

**The store.**

- `create`, `ensure`, `clear` and `remove` answer an error wrapping
  `credential.ErrUnsupported` while the root is not mounted, and touch
  nothing.
- `create` makes the directory and may be repeated.
- `ensure` returns a directory that exists as it is. A missing one is
  rebuilt from the row's snapshot, or made empty without one, in a temporary
  directory renamed into place; a directory another replica rebuilt first is
  kept and the temporary one dropped. A symbolic link or a file in its place
  is an error. A credential whose row is gone or that is being deleted gets
  no directory and an error wrapping `credential.ErrUnavailable`; the row is
  read again once a rebuilt directory is in place, and the directory is
  removed again when the credential was deleted meanwhile.
- `clear` takes the kind's `Lock`, waiting at most `renew-timeout` and
  clearing without it after that, and deletes every entry, following no link.
  A generic kind has no lock.
- `remove` clears and deletes the directory. It needs neither the
  credential row nor the tenant, so it works after the row or the tenant is
  gone; a missing directory is a success.
- `create` and `ensure` tell the watcher about a directory they made or
  rebuilt, so it is watched before the next round.

**A scan round** does nothing while the root is not mounted. Otherwise it:

1. starts the watcher with the round's context when none runs;
2. reads every directory credential not being deleted, skips the tenants
   that are deleted, enters the others through `EnterRegistered` whatever
   their status, keeps each credential's watches in step with its directory
   and inspects it, a failure being logged without stopping the round;
3. asks `renewer.renew` in `renewBackground` for each valid credential of a
   `DirKind` this module can refresh whose directory has gone idle;
4. sweeps the `Runner`, when there is one, logging a failure;
5. runs `reclaimRound`.

It answers an error only for a step that fails as a whole, such as the
credentials or the reclaim table not being readable.

**The watcher only makes a change seen sooner; the scan is what every change
is found by.** It watches each credential directory and every directory below
it, one watch each and none recursive. From the first event queued it gathers
events for `watchDebounce`, whatever their operation, then inspects each
credential they belong to once. A directory that appears is watched, and then
every directory already below it, before the credential is queued, so a file
written before the watch existed is read by that inspection. The directories
are listed through an `os.Root` on the credential directory, so the walk
reaches nothing outside it. A watch that cannot be added, a watcher that cannot be made
and an overflow each log one Warn; an overflow also queues every watched
credential. The scan round drops the watches of directories that are gone. The
watcher stops when the round's context is done or when `Close` runs; the
module's `Stop` calls `Close`, after which no round starts it again.

**Refresh.** What a refresh does is the kind's: the package gives
`DirKind.Refresh` the handle, the `Runner` and a `RunSpec` holding the
configured image, the run identity recorded on the row, the directory and
`refresh-timeout`, and inspects the directory again afterwards whatever the
refresh answered, through the same gate as the scan and the watcher, waiting
and inspecting for at most `renew-timeout`. A failed refresh is logged at
Debug; the Warn is the renewal entry's. A kind whose `NeedsRunner` is true is not refreshed without
a runner, an image or a run identity.

**For kind authors.** `Dir.Flock` takes a flock(2) lock, which on a local file
system does not see fcntl record locks: a kind whose official tool locks with
record locks cannot exclude the tool through `Dir.Flock`, and its `Lock` takes
the tool's kind of lock. A tool that locks by making a directory records a
process ID from the container's PID namespace, which tells the host nothing
about whether the holder lives; such a lock outlives a killed holder, and
`Lock` does not judge a lock stale by that ID. `clear` already goes on after
`renew-timeout`.

**Tests.** `dirhelpers_test.go` holds `dirFixture`: a manager with the real
`dirStore` over a fresh root under `t.TempDir()`, `testDirKind` and a generic
kind. Symbolic links and pipes are made by `dirSymlink` and `dirMkfifo`
(`os.Symlink`, `unix.Mkfifo`) in files built for `unix`; the assertions for
Windows are in files built for `windows` and are only type-checked. A unix socket entry is bound under a
short directory made by `os.MkdirTemp("", ...)` and renamed into the
credential directory, because a socket path is limited to 107 bytes on Linux
and 103 on darwin; such a case fails, naming the length, when `TMPDIR` is too
long, and runs with a shorter `TMPDIR`. The cases that make a directory `000`
fail when run as root, which reads and writes regardless of permission bits.
The watch cases drive the debounce with the manual clock and wait through
`coretest.Scale`. The cases that read or write the tables also run on
PostgreSQL under the `integration` tag, as described below.

## Authorization and the oauth kind

- **A session row keeps no address and no plain `state`.** `Begin` returns the
  `state` and the authorization address once; the row keeps the SHA-256 digest
  of `state` in `state_digest`, and the PKCE verifier, the device code and the
  user code in encrypted columns. `Complete` finds its session by that digest.
- **A call claims a session before it asks the provider.** The claim is one
  conditional update that writes a random `claim_holder` and a `claim_until`
  on the database clock, only while the session is pending and unclaimed;
  `Poll` also requires `last_polled_at` plus `poll_interval` to have passed.
  A call that finds the session claimed by another call rereads it in real
  time until `renew-timeout` and answers `ErrPending` when nothing settled
  it. A `Poll` whose interval has not passed does not ask the provider and
  answers `ErrPending` at once. A temporary failure releases the claim and
  leaves the session pending.
- **Storing the result is one transaction through `m.transact`**, conditioned
  on the session still existing under this call's claim. A failed condition
  drops the tokens without revoking them. A reauthorization tells the holders
  through `changes.bump` alone and calls no listener itself.
- **The `oauth` original state holds `provider` and, when the provider issued
  one, `refresh_token`; the shared value holds `access_token` and
  `token_type`.** The renewer reads the provider configuration through the
  name in the state, because `Renew` sees no credential row.
- **A failed session keeps one of these reasons** in `reason`, and later
  `Complete` and `Poll` calls answer `ErrAuthFailed`: `denied`, `rejected`,
  `expired`, `name-taken`, `quota-exceeded`, `account-changed`, `conflict`,
  `not-found`. The list is exhaustive.
- **No error, log line or `Reason` carries a `state`, a code, a device or user
  code, a token or a provider's answer.** A provider's failure is classified
  first; an `oauth2.RetrieveError` is never wrapped, because its message
  repeats the answer.

`config.rootCAs` is set only by tests and left nil by the configuration
decoding; nil means the system roots. The tests of the authorization trust the
fake provider `pkg/credential/internal/oauthtest` by setting it to the pool of
the fake's authority, and run without `SSL_CERT_FILE`. `authtest_test.go`
holds `newAuthFixture`, which builds a test manager whose configuration points
at a fake provider; a case that needs a session to expire, a claim to lapse or
a poll interval to pass changes the row's millisecond columns, never waits.
`auth_flow_test.go` runs a code flow, a device flow and a reauthorization
through to `Renew` and `Discard` with the real oauth renewer and provider
clients. Run them by name, for example:

```sh
go -C pkg test ./credential/manager/ -run '^(TestAuthorizationCodeJourneyAtTheManager|TestDeviceJourneyAtTheManager|TestReauthorizationThenRenew)$' -count=1
```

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

A renewal case builds its manager with `newRenewRig` from
`renew_helpers_test.go`, which keeps the real `newRenewer`, declares one test
kind of each sort and registers a tenant; `newRevokeRig` in `revoke_test.go`
also keeps the real `newRevoker`. The value issued per holder comes from the
`PerHolder` test kind. Lifetimes, backoff, idleness and deadlines advance with
the manual clock. A case about the lease writes `lease_until` relative to the
database clock's present reading (`leaseCredential`, `leaseUse`) and never
sleeps.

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

## Assembly

The module is `credential.manager` (`ModuleName`). Its configuration items and
its settings both live under that name, and `init` in `module.go` registers
`Module()` with `core.ProcessRegistry`. The design's configuration and settings
sections say what each item means; this section records the shape the code
gives them.

### Configuration

`config.go` declares three items, all from the primary source or the
environment: `directory-root`, `providers` and `kinds`. `providers` is marked
sensitive because it holds client secrets. `readConfig` decodes and validates
them; the module reads it in `Prepare`, so a bad value fails the assembly
before anything is built, and again in `New`. Every error it builds wraps
`manager.ErrInvalidConfig`, names the full key, such as
`credential.manager.providers[acme].token-url`, and never repeats an address,
since an address may hold a credential. A decoding error from the host comes
back as it is.

- `directory-root` is empty or an absolute path. Empty accepts no directory
  kind.
- `providers` is a list. The keys of an element are `name`, `auth-url`,
  `token-url`, `device-url`, `revoke-url`, `userinfo-url`, `client-id`,
  `client-secret`, `redirect-url`, `scopes` and `allow-private`. `name`,
  `token-url` and `client-id` are required, a name is declared once, and
  `redirect-url` is required when `auth-url` is set. Every address is `https`,
  has a host and carries no user information. A key that names none of these is
  rejected: the configuration does not check keys inside a container, so the
  element keeps the unclaimed keys in a `config:",remain"` map and the module
  reports the first.
- `kinds` is a map from kind name to an element with the typed keys `image` and
  `idle-after` (never negative; zero takes the value the kind gives) and every
  other key kept verbatim in the same way. `kindConfig.tree` is those other keys
  plus a non-empty `image`, so `Support.Config` and `Support.ConfigList` read
  what the kind declared. This module validates one subtree only:
  `kinds.ssh-agent.agents` maps an agent name to an entry with a required
  absolute `socket` and an optional `tenants` list of tenant identifiers, and no
  other key. It never touches the socket. The keys of any other kind belong to
  the module that declares the kind.
- An agent name is 1 to 64 characters of `a-z`, `0-9`, `-` and `_`, starting
  with a letter or a digit (`validAgentName`). A dot is excluded because
  `Support.Config` walks the subtree by dot-separated segments.
- `registerSecrets` registers each non-empty client secret as a literal
  redaction rule. It runs before the module's logger is bound, because a rule
  governs only loggers bound after it.

### Settings

`settings.go` declares the thirteen settings of the design, their defaults and
their domains. Each is a `settingSpec` whose `admits` function judges both a
write and a read, and each has a title and a description under
`credential.manager.<setting>.title` and `.description` in `locales/`.
`settingsTunables` implements `tunables` over `settings.Store`, which may be
nil. A read that fails, or returns a value outside the domain, answers the
declared default and logs one Warn for that fault; the line is not repeated
while the cause is unchanged and the fault is forgotten once the setting reads
well again. `leaseDuration` is never shorter than the renewal's time limit plus
one minute. `tenantMaxCredentials` reads the tenant layer, and an identifier
outside the tenant domain answers the default without reading, because the
settings package panics on one.

### Built-in kinds

`builtin_kinds.go` declares `static`, `oauth`, `directory`, `ssh-key` and
`ssh-agent` as resources of the module. `static` is a free-form value kind,
`oauth` is a value kind only an `Authorizer` creates, `directory` is the
directory form with no refresh, and `ssh-key` and `ssh-agent` are signing kinds
that take `private_key` and `agent`. None carries an implementation: the
registry puts the manager's own renewer and signers into `oauth`, `ssh-key` and
`ssh-agent` when they are looked up, and `static` and `directory` have none.
`ssh-agent` is declared whether or not an agent is configured. A kind a second
module declares under a taken name fails the assembly, and the kinds of a module
reported as disabled are dropped.

### Audit

`audit.go` builds the module's `audit.Vocabulary` from the six actions in
`shared.go`: `credential.manager.value.issued`, `value.renewed`,
`directory.refreshed`, `credential.invalidated`, `credential.removed` and
`signature.made`. Each has the title key `<action>.title`. The vocabulary
declares no outcome, since `audit.admin` declares `success` and `failed` for
every module. A row is written with `writeAudit`; its detail holds identifiers
only, and the credential's ID is under `credential_id`.

### Descriptor, `Init`, `Start` and `Stop`

`Module()` requires the database, `tenant.Catalog` and `catalog.TxCatalog`.
Settings, clock, meter provider, logger, `authn.Accounts`, `authn.Memberships`,
the event bus, the outbox and audit are optional, and the module runs without
them. It provides `Credentials`, `Uses` and `Authorizer` exclusively and the two
authn lifecycle hooks beside any other provider. The `credential.Runner` and
the `credential.Listener` values are not requirements: `Init` takes whichever
the assembly delivers, and subscribes through `subscribeMembers` only when an
event bus is present.

`Start` runs in this order and stops at the first error:

1. The encryption check. `checkEncryption` seals and opens one value through the
   database's field encryption without touching a table. A database with no
   field-encryption key answers an error wrapping `ErrInvalidConfig`, so the
   process fails at start rather than at the first `Create`.
2. The diagnostics. `logDiagnostics` writes one Info line, with the field
   `missing`, for each absent part of a complete assembly: `runner`, `outbox`,
   `accounts`, `memberships`, `directory-root`, or `directory-root-marker` when
   the root is configured but not mounted. A complete assembly writes none, and
   an absent event bus is not reported.
3. The metric callbacks, through `registerGauges`, when there is a meter.
4. The renewal loop `credential.manager.renew` and the scan loop
   `credential.manager.scan`.

Both loops tick every ten seconds, the lower bound of `renew-interval` and
`scan-interval`, run a round when they start, and do not back off after a
failed round. `pacedRound` reads the interval anew at each tick and runs the
body only when that interval has passed since the last round began, so a
changed setting takes effect on the next round. The scan loop runs `scanRound`
only when `directory-root` is set and `reconcileMembers` only when both authn
capabilities are assembled; a failure of one does not stop the other, and their
errors are joined.

`Stop` does nothing before `Start` or after a `Stop`. Otherwise it unregisters
the metric callbacks, stops the two loops, and closes the directory store when
it implements `io.Closer`, then returns the joined errors.

### Running the assembly cases

The cases are named by area: `TestConfig*` and `TestAgentNameValidation` for
the configuration; `TestSettings*` and `TestTunables*` for the settings;
`TestBuiltinKinds*` for the kinds; `TestAudit*` for the vocabulary;
`TestModule*` for the descriptor and `Init`; `TestStart*`, `TestStop*` and the
two loop cases `TestRenewLoopGatesOnSetting` and `TestScanLoop*` for the start
and stop sequence; `TestLocaleKeysAreAllDeclared` for the locale resources. Run
them by name as under Tests above. They use SQLite and need no compose backend.
