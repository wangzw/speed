# pkg/authn/account

The account store of the authentication capability, registered as
`authn.account`. It owns the tables for the accounts, the identifiers they are
found by, the contact reservations they own, their external
identities and tenant memberships, their password credentials and the failure
back-off; it delivers eight capabilities
exclusively — `Accounts`, `AccountAdmin`, `Signups`, `SignupVerification`,
`Passwords`, `Memberships`, `MembershipCleanup` and `Throttle` — and the
transaction-aware `provisioning.MembershipWriter` beside them, and it creates
an account and moves it between disabled, enabled and deleted, calling every
`AccountLifecycle` hook after the transaction commits. An account's creation and
deletion also call the required `provisioning.AccountProvisioning` seam inside
the transaction, so what a user account owns is created and ended with it. An
explicit membership
removal takes every optional `MembershipGuard`'s tenant lock, then asks the
guards, and holds the locks across the removal's commit before calling every
`MembershipLifecycle` hook; the account-deletion cleanup removes through
`MembershipCleanup`, which asks neither.

No other module reads these tables. Every module that needs an account, a
credential, a membership or a back-off takes one of the eight interfaces from the
registry; the `*gorm.DB` stays inside this package, and so do the migrations.

The API is the package's godoc and the interface comments in `pkg/authn`.

## Boundaries

- **The eight interfaces are one instance.** The method names of `Accounts`,
  `AccountAdmin`, `Signups`, `SignupVerification`, `Passwords`, `Memberships`,
  `MembershipCleanup` and `Throttle` are pairwise disjoint, which is what lets
  the one `*product` satisfy all of them. `Memberships` reads one membership as
  `Membership` and writes as `Put`, never `Get` or `Set`, so that a name never
  collides with `Accounts.Get` or `Passwords.Set`. A new method must not reuse a
  name another of the eight already has.
- **A creation and a deletion provision in the transaction, not after it.**
  `provisioning.AccountProvisioning` is a required dependency, resolved in
  `Init`; an assembly that supplies none does not start. `Create` and
  `Signups.Register` call `ProvisionAccount` after the account row, its
  identifiers and its credential are written and before the creation event is
  staged, and `Delete` and the unverified-account sweep call
  `ProvisionAccountDeletion` after `eraseAccount` and before their transaction
  returns. The seam is handed the transaction itself and must write through it;
  a failure rolls the account back. The facts of a deletion are read before the
  erase, because the erase takes the username identifier and the display name
  away. `SetStatus` calls neither method. Work a provisioning implementation
  owes after the commit — a roster or policy snapshot reread, an event — is
  registered with `db.AfterCommit` on the `db.WithAfterCommit` scope the module
  puts on the context, and the module runs it once the transaction has
  committed; the implementation logs its own failures.
- **The member listing narrows by account kind.** `Memberships.Members` reads
  `MemberQuery.Kind`: the zero value lists every kind, and a non-empty value
  lists only accounts whose `kind` column holds that kind, without changing the
  account-identifier order or the cursor. It combines with `Query`; a kind that
  is not `Valid()` is `authn.ErrInvalidArgument` before any read.
- **A service account's membership is immutable and ends with its tenant.**
  `Put`, `PutJoining`, `Remove` and the transaction-aware `PutMembershipTx`,
  `PutJoiningTx` and `RemoveMembershipTx` refuse a `service` account with
  `authn.ErrServiceAccountMembership` without changing a row. `Create` writes a
  new account's membership through an unexported writer without that check, and
  `RemoveMembershipForDeletion` and the account erase are not refused.
  `RemoveTenantMembershipsTx` deletes a tenant's memberships and, in the same
  transaction, tombstones the tenant's service accounts with the erase `Delete`
  uses and calls `AccountProvisioning.ProvisionAccountDeletion` for each; its
  after closure publishes the events and runs `AccountDeleted` for each
  tombstoned service account, returning `ErrCleanupIncomplete` when a hook
  fails.
- **`provisioning.MembershipWriter` is the transaction-aware membership
  surface.** `PutMembershipTx`, `PutJoiningTx` and `RemoveMembershipTx` take
  the caller's `*gorm.DB` and return the publication for after its commit; they
  are what a provisioning implementation calls to write a membership in the
  account's transaction. `PutJoiningTx` is `PutJoining`'s in-transaction form:
  the account ends as an active member only when it had no membership or its
  membership is still active, a suspension is never resumed, and the
  invitation's acceptance uses it to put the join and the role binding in one
  transaction. `MembershipTx` reads one membership in that
  transaction after taking the account's row — the lock a membership write
  takes — so a caller acting on the answer is not overtaken by a concurrent
  suspension. The `Memberships` surface opens a transaction of its own and is
  the wrong path inside one. The tx methods ask no `MembershipGuard` and call no
  `MembershipLifecycle` hook, as `RemoveMembershipForDeletion` does not.
- **`LinkExternalForMember` checks the membership under the membership row's
  own lock.** In the transaction that writes the binding, it first takes the
  account row's lock as `Put` and `Delete` do, then writes the account's
  membership row in the tenant without changing it, which takes the row's lock
  on PostgreSQL (the database write lock on SQLite), and then reads it. Every
  path that removes or suspends a membership writes that row, so neither falls
  between the check and the binding. Taking the account row first puts the
  write behind a deletion, which erases the account and then removes the
  membership, so a concurrently deleted account answers `ErrAccountNotFound`
  and no binding is left on its tombstone.
- **A table's name is one constant in three places.** A migration file, the
  model's `TableName` and the `table…` constant in `rows.go` all name the same
  table, and the `tables` list is what `Start` probes. A change to a name
  changes it in the constant, in every migration file of both dialects and
  wherever a raw statement writes it.
- **The hot and competing writes are raw SQL; the rest go through the model
  path.** `Touch`, the atomic increment of `authn_throttles` and the rehash's
  compare-and-swap are raw, so they leave no audit row and no tenant plugin
  touches them; a password credential is written by raw SQL so that its
  plaintext never enters a statement log. The audited writes — creating,
  changing status, deleting, binding and unbinding, and the memberships — go
  through the model path. A password, a credential or a token never reaches a
  statement text, a log line, an error or an event; only a PHC entry is ever
  stored.
- **The module imports neither `pkg/tenant` nor the session, factor or SMS
  modules.** A tenant is a string here; the cross-module cleanup goes the other
  way, through `AccountLifecycle` and `MembershipLifecycle`, which the cleaning
  modules implement and this one takes up with `core.ResolveAll`. A hook runs
  after the transaction it cleans up after has committed, never inside it. A
  state-change or deletion hook must not read the account row beyond the
  tombstone, and a membership hook must not read the membership row, which is
  gone; `AccountCreated` runs while the account exists, may read it, and does
  nothing when a retry finds the account deleted.
- **An explicit membership removal is locked, guarded, and cleaned after it
  commits.** `Memberships.Remove` takes every optional `authn.MembershipGuard`'s
  `Lock(ctx, tenant)` before it reads the row, asks the guards (they stand side
  by side, taken up with `core.ResolveAll`; any refusal refuses) only when a
  membership row is there to remove, and holds the locks across the removal's
  commit; a guard's `authn.ErrLastTenantAdmin` leaves the row in place, any
  other guard error is `ErrUnavailable`, never a pass, and a lock that cannot be
  taken is `ErrUnavailable` too, with neither the guard nor the row touched. A
  guard implementing `authn.SharedMembershipLock` names the lock object it
  takes, and several guards wired to one object have it taken once: a
  non-reentrant lock taken twice by the same removal would wait on itself. That
  object is the authorization module's `authz.TenantLock`, which
  `Manager.DeleteBinding` takes as well. It then calls every
  `authn.MembershipLifecycle` hook, including on a retry whose row is already
  gone, and a failing hook makes the call `ErrCleanupIncomplete`. Account
  deletion does not come through `Remove`, so it consults neither the guard nor
  the membership hooks; its own `AccountDeleted` hook and the membership events
  are its paths, and its cleanup collects rows through
  `MembershipCleanup.RemoveMembershipForDeletion`, which asks neither.
- **Deleting or suspending an account asks the optional owner counter first.**
  `Delete` and a disable through `SetStatus` ask `authz.TenantOwnerCounter`
  before they write anything. An account that owns an active business tenant
  is refused with `authn.ErrAccountOwnsOrganization` — a
  `*authn.AccountOwnsOrganizationError` whose `Tenant` names the organization
  — and nothing is erased or disabled; the personal tenant does not count,
  because the host's `WriteGuard` excludes it and it follows the account. A
  counter that cannot answer is `ErrUnavailable`, never a pass. The deletion
  asks the owner before the last-administrator floor, so an owner who is also
  the only administrator gets the ownership refusal.
- **Deleting an account asks the optional tenant-administrator counter before
  the tombstone.** `Delete` reads the row first and skips the check for a
  tombstone, so repeating a delete still finishes interrupted cleanup. A live
  account the counter names as a business tenant's only user-account tenant
  administrator is refused with `authn.ErrAccountLastTenantAdmin` — a
  `*authn.AccountLastTenantAdminError` whose `Tenant` names the organization —
  and nothing is erased; that sentinel is distinct from the membership
  removal's `ErrLastTenantAdmin`, so a surface can answer the deletion's own
  409. A counter that cannot answer is `ErrUnavailable`, never a pass. The
  deletion holds the counter's account-administration lock from before the
  check until its cleanup has run, so two deletions of one tenant's
  administrators, or a deletion and a binding or membership removal, cannot
  each read the other as present and then together leave the tenant with none;
  a lock that cannot be taken refuses the deletion. An assembly that supplies
  no counter keeps the deletion behaviour it had before the seam existed.
  `TestDeletingTheLastTenantAdministratorIsRefused`,
  `TestDeletingAnAccountWithASecondTenantAdministratorProceeds`,
  `TestAnUnreadableCounterRefusesTheDeletion`,
  `TestTheDeletionHoldsTheTenantLockAcrossTheCheckAndTheCleanup`,
  `TestALockThatCannotBeTakenRefusesTheDeletion`,
  `TestNoCounterKeepsTheExistingDeletionBehaviour`.
- **Every time written to the database or bound to a query goes through
  `internal/clock` and is converted to UTC.** The SQLite driver compares times
  as text, so a non-UTC value makes `valid_after`, a back-off's lock and an
  expiry compare wrongly; the model path's `CreatedAt` and `UpdatedAt` are
  assigned explicitly, since GORM's `NowFunc` reads the local zone.
- **`Prepare` states enabled and nothing else; `New` reads no table.** Whether to
  run is the command's decision. `Start` probes every table and refuses with
  `ErrNotMigrated` when one is missing, which is what tells a host to take the
  module in statically in the command that migrates.
- **`signup` and `password-signup` are settings, declared here and read on every
  decision.** Both default to the strict value (`closed`); a move to `open` is a
  relaxation, so the `settings.changed` subscriber writes a `Warn` and a
  best-effort `authn.settings.relaxed` audit row naming the key and the direction
  (`relax.go`). A process that starts with a switch already relaxed writes the
  same `Warn`. `Signups.Register` reads `password-signup` itself and is its
  authority; a caller that reads the same key before validating its input is
  only pre-checking, never deciding. The login engine reads `authn.account.*` by
  path through its optional settings store; this module is the only declarer.
  The cost settings, the registration budgets (`signup-ip-limit`,
  `signup-global-hourly`) and the remaining runtime parameters are settings too,
  read on every use and judged against their declared domain when read as well as
  when written. Their moves are watched by the same subscriber: a smaller cost or
  wait, a larger free-attempt count, and a budget raised are relaxations, and
  `signup-ip-limit` is not monotone — zero turns it off, so a positive value moved
  to zero is `to-zero` and a positive value raised is `increase`, while a positive
  value lowered is a tightening. The config schema does not carry the two
  switches: a config file naming one fails startup as an unknown key.
- **Self-registration is one transaction and one state machine.**
  `Signups.Register` derives the password under `signup-concurrency`, a width of
  its own with no memory budget that never takes a place from a password login,
  and then writes in one transaction the enabled account with `signup_state` 1, a
  username identifier written through `self`, the credential and one email
  reservation in `authn_pending_contacts`. It sends no email and creates no
  session. The reservation's global unique index on `(kind, value)` is the only
  arbiter of the address: a registration that loses it answers
  `authn.ErrContactTaken`, and an unproved reservation is accepted until the
  address is proved or the account is deleted. Proving an address disposes only
  the same-value reservation: an unproved one for an address the account
  replaced stays in place until the account is deleted.
  `authn_pending_contacts` is the reservation table for contacts. A row with an
  empty `verified_at` is an unproved target a registration wrote; `AddIdentifier`
  of an email address brings this account's row to proved now or inserts one, and
  a reservation another account holds answers `authn.ErrContactTaken`. A proving
  phone deletes the same-value pending target and changes no state; `admin`,
  `import-unverified` and `self` no longer leave an email reservation unproved.
  An email address the account already holds as an identifier is rewritten in
  place: a proving way brings it up to proved with the row's `verified_at` and
  `verified_via` rewritten, while a way that does not prove ownership applies
  only to a row without a proof, so an already-proved row keeps its way and
  instant. No second row is inserted and no identifier-changed event is
  published. A same-value phone number's write follows the same rule.
  `RemoveIdentifier` of an email deletes this account's reservation, releasing the
  address; removing the last proved email of a self-registration moves
  `signup_state` back to 1, keeps the instant and rebuilds no reservation. The
  verification read then reports pending only while another unproved address
  remains, and none once the account holds no email at all. A username is never
  removable: `RemoveIdentifier` refuses it with `authn.ErrUsernameImmutable`,
  answered 409 `username-immutable`, before every other rule, and deleting the
  account itself is not limited by it. The login-name rule therefore covers only
  an email address: an account holding a password credential, left without a
  username by a write around this surface, answers `authn.ErrIdentifierRequired`
  when its last chosen proved email address is removed, and the transaction rolls
  back, since the password would then authenticate nothing. Removing any
  identifier that would leave the account with no password credential, no proved
  phone number chosen as a sign-in way and no external identity answers
  `authn.ErrLastLoginMethod`; an unproved or unchosen phone number does not
  count, and removing a phone number never triggers the login-name rule.
  `Create` always writes `signup_state` 0 and writes only identifiers; an email
  address also writes a proved reservation, and a reservation another account
  holds answers `authn.ErrContactTaken`. With `CreateAccount.External` — only
  for `Via` `signup` or `jit` — it writes the (provider, subject) binding right
  after the account row, in the same transaction; with
  `CreateAccount.Membership` — only for `Via` `jit` with the binding or for
  `Kind` `service` — it writes the tenant membership in the same transaction
  through the unexported writer before the provisioning seam. A `service`
  account requires that membership and `Via` `admin`, and refuses a username,
  email, phone, password, password hash, required-MFA flag and external
  binding; a field outside those rules is `authn.ErrInvalidArgument` and writes
  nothing, and the admin route answers 400 `bad-request`. The module holds no
  service secrets: no account table, migration, sweep, deletion path or setting
  names them. The way a username came about is `UsernameVerifiedVia`, whose zero
  value is `admin`.
- **The verification read is judged from the identifiers, not the column.**
  `SignupStateOf` reports Verified when a user account holds an email identifier
  whose way of verification proves ownership (the earliest `verified_at`, ties
  broken by identifier; `Since` is `signup_verified_at`, or that identifier's
  instant when the column is empty). It reports Pending when no email is proved
  but the account has an unproved email identifier (`admin`, `import-unverified`
  or `self`) or a reservation with `verified_at` empty (the earliest by
  `created_at`, ties broken by identifier, across both). It reports None when the
  account has no email address at all, and for every kind but user. None is
  therefore "nothing to verify", not "not a self-registration": an account an
  administrator created with an email address reads Pending until that address is
  proved, and one with no email address is not gated. The column is still
  maintained for the sweep, which deletes only `signup_state` 1 accounts and
  never an administrator-created one. Proving an email writes `signup_verified_at`
  the first time, on any account, so `Since` is available without a
  self-registration.
- **The unverified-account sweep has its own switch and interval.** It deletes
  only an account with `signup_state` 1, no `signup_verified_at`, no email
  identifier written through a proving channel, and `COALESCE(last_login_at,
  created_at)` older than `unverified-ttl`. The conditions are read once to pick
  a batch and re-judged in each deletion's own transaction under a lock of the
  account row, so an account that proved an address or logged in in between is
  skipped; a deletion erases the identifiers, credential and contact reservations
  with the row, through the same body `Delete` uses. `unverified-ttl` of
  zero turns it off, and `unverified-sweep-interval` is read before every pass,
  so a change needs no restart. `authn_pending_contacts` has no sweep of its own:
  its rows go with the account.
- **`password-algorithm` is a setting, declared here and read at every hash
  write.** It is `argon2id` (the default) or `pbkdf2-sha256`; enrollment and the
  post-login upgrade both read the current value. A read that fails or lands
  outside the domain does not fall back to another algorithm: enrollment and a
  password change answer `authn.ErrUnavailable`, and the post-login upgrade is
  skipped with one `Error` naming the key while the login itself still succeeds.
  The one exception is a key no declaration covers: the store reserves that
  answer for a defect in this module's own schema, so the declared default is
  written and the defect is reported at `Error` rather than blocking every
  password write.
  A move to `pbkdf2-sha256` is a downgrade, so the `settings.changed` subscriber
  writes a `Warn` and a best-effort `authn.settings.relaxed` audit row with
  direction `downgrade`; a move back to `argon2id` writes nothing. The config
  schema no longer carries the item: a config file naming it fails startup as an
  unknown key.
- **This module is the one declaration of the relaxed-setting audit row.** Its `audit.Vocabulary` names `authn.settings.relaxed` and the outcome `relaxed` (kind `other`), with both titles in its catalog in zh-CN and en-US; the other modules that write the row do not declare it again.

## How to run it

From the module directory:

```
env -C pkg go build ./authn/account/...
env -C pkg go test ./authn/account/... ./authn/provisioning/... ./authn/internal/password/...
env -C pkg go test -race ./authn/account/...
env -C pkg golangci-lint run ./authn/account/... ./authn/provisioning/... ./authn/internal/password/...
```

Run `golangci-lint` from `pkg`, never from the workspace root with an absolute
path: run from outside the module it reports a typechecking error and still
exits 0.

The cases run on SQLite and on PostgreSQL. `dbtest.SQLite` needs nothing;
`dbtest.Postgres` takes a database from `pkg/internal/pgpool/pgtest`, on the
server the repository's compose stack brings up. The PostgreSQL leg carries the
`integration` tag, so a default run compiles none of it, and an integration run
fails when nothing answers there. A case that ends a
`testClock`'s instant far from the real one will disagree with a statement that
read the real clock, which is how a module that bypasses `internal/clock`
fails here.
