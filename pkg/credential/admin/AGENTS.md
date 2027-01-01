# pkg/credential/admin

The credential capability's management module. It mounts two groups of
credential routes, the tenant group under `/api/v1/tenants/:tenant/credentials`
and the self-service group under `/api/v1/credentials`, and delivers no
capability of its own: every route reaches the core through
`credential.Credentials` or `credential.Authorizer`, and the module holds no
credential record, table or transaction.

The descriptor declares the static feature `credential.admin`, present whenever
the module is in force. The module prepares as enabled, never as auto.

Besides the routes, the module subscribes to the credential events that tell a
credential's owner something and dispatches two notification types for them
(see "Owner notifications").

## What the module is for

- **It holds a request to the group it arrived on.** The tenant group reaches
  only tenant-level credentials, the self-service group only the caller's own
  user-level ones. An object outside the group's scope answers the same 404 as
  one that does not exist.
- **It never returns a secret.** A credential view carries no field and no
  field value; a field value appears only in a request body. The log and the
  audit detail never hold one either. An authorization's `state` and `url`
  appear only in the answer that begins it, and no `state`, `code`, device code
  or user code is logged or audited.
- **It writes the audit row before the action**, outside any transaction, and
  does not carry the action out when the row cannot be written.
- **It declares the two permissions** `credential.read` and
  `credential.manage`, both tenant-governed, with `credential.manage` marked
  dangerous: holding it lets the holder swap a credential that every user of it
  in the tenant then uses. The module grants them to no role.

What it does not do:

- It does not keep credentials, renew them or hand out a value. Who uses which
  credential is decided by the code that uses it through `credential.Uses`; no
  route here returns a secret or touches an execution environment.
- It serves no platform-domain route. A platform operator sees nothing of a
  tenant's credentials through it, except as an impersonated member sees them.
- It exports no MCP tool: a write route's body carries secrets.
- It owns no table and no migration set.

## Routes

| Method | Relative path | Tenant group | Self-service group | Answer |
|---|---|---|---|---|
| GET | `/` | `credential.read` | the caller's own | 200 list |
| GET | `/kinds` | `credential.read` | any member | 200 kinds and providers |
| GET | `/:id` | `credential.read` | the caller's own | 200 view |
| GET | `/:id/holders` | `credential.read` | the caller's own | 200 list |
| POST | `/` | `credential.manage` | owned by the caller | 201 view |
| PUT | `/:id/secret` | `credential.manage` | the caller's own | 200 view |
| PATCH | `/:id` | `credential.manage` | the caller's own | 200 view |
| POST | `/:id/disable` | `credential.manage` | the caller's own | 204 |
| POST | `/:id/enable` | `credential.manage` | the caller's own | 204 |
| DELETE | `/:id` | `credential.manage` | the caller's own | 204 |
| POST | `/authorizations` | `credential.manage` | owned by the caller | 201 session view |
| POST | `/authorizations/complete` | `credential.manage` | the caller's own | 200 completed view |
| POST | `/authorizations/:auth/poll` | `credential.manage` | the caller's own | 200 session view |
| GET | `/authorizations/:auth` | `credential.read` | the caller's own | 200 session view |
| DELETE | `/authorizations/:auth` | `credential.manage` | the caller's own | 204 |

The tenant group's relative paths follow `/api/v1/tenants/:tenant/credentials`;
the self-service group's follow `/api/v1/credentials`. Every route is declared
open on the authorization middleware (`authz.Gate`), and the module makes the
decision itself. `DELETE` takes the query `force=true` to delete a credential
that holders still use; without it a used credential is a 409 `in-use`. The
list is not paginated.

The create body carries `name`, `description`, `kind` and `fields` (a map from
field name to a JSON string), and the self-service group's `unattended`; the
tenant group has no `unattended`, because a tenant-level credential is always
unattended. The replace body carries `fields` only. The update body carries
the members to change: `name`, `description` and the self-service group's
`unattended`. A kind that can only be obtained through an authorization cannot
be written through create or replace, and a directory-form kind takes no
fields.

`GET /kinds` answers `kinds[]` with `name`, `form`, `creatable`, `free_form`,
`inputs` and `optional_inputs`, and `providers`, the names the configuration
declares.

## Authorizations

The five authorization routes obtain a credential from a provider through
`credential.Authorizer`. Both groups serve them with the same handlers
(`beginAuthorization`, `completeAuthorization`, `pollAuthorization`,
`showAuthorization`, `cancelAuthorization`), and the group's difference reaches
a handler through the pipeline's `caller`. Begin, complete, poll and cancel are
write routes, so the decision order's write steps apply to them and not to
show. The routes are declared open and export no MCP tool.

- **Begin** takes `provider`, `flow` (`code` or `device`), `name`,
  `description`, `scopes` and, to authorize an existing credential again,
  `credential`. `provider` and `flow` are required, and `name` is required
  unless `credential` is given; a bad body is a 400 `invalid` before any
  audit row. A named `credential` is read through `credentialInScope`, so one
  outside the group's scope or missing is a 404 before the audit row and the
  `Authorizer` is not called. Without `credential` the module generates the
  new credential's identifier (`AuthRequest.NewID`) and writes it into the
  audit row before the call. `Owner` and `CreatedBy` are the group's owner and
  the effective account, as for create. `Unattended` is true in the tenant
  group and false in the self-service group; a member allows unattended use
  afterwards through `PATCH /:id`.
- **Complete** takes `state` and `code`. `state` is required. The group's
  owner goes to `Authorizer.Complete`, which holds the session to it and
  answers `ErrNotFound` for another group's session, a 404.
- **Poll** reads the session (`sessionInScope`), writes the audit row, then
  calls `Authorizer.Poll`, which asks the provider once.
- **Show** reads the session and never asks the provider or writes an audit
  row.
- **Cancel** reads the session, writes the audit row, then calls
  `Authorizer.Cancel`. A session another call is completing is a 409
  `authorization-busy`.

`sessionInScope` reads the session and answers the not-found fault for one
that has expired (judged by `time.Now()`) or lies outside the group, so poll,
show and cancel never reveal another group's session.

The answer is one view, `CredentialAdminAuthorizationView`, with `id`,
`status` (`pending`, `completed` or `failed`), `flow`, `expires_at`, `url`,
`state`, `user_code`, `verification_url`, `interval` (whole seconds, rounded
up, device flow only), `credential` and `reason`. A member with no value is
`null`. Only the begin answer carries `state` and `url`, and only of the code
flow; the device flow's begin answer carries `user_code`, `verification_url`
and `interval`. The completion answer carries `status` and `credential` and
nothing of the session. `reason` is set only for a failed session and only
when it is one of `authReasons`: `denied`, `rejected`, `expired`,
`name-taken`, `quota-exceeded`, `account-changed`, `conflict`, `not-found`.
`credential` is the credential view of a completed session, and `null` when
the credential no longer exists.

A poll the provider has not completed answers 200 with `status` `pending`.
`Authorizer.Poll` returns no session in that case, so the handler reads the
session once more (which does not ask the provider) to fill `interval` and
`expires_at`; when that read fails the answer is `status` alone. A poll or
completion that ends in `ErrAuthFailed` is a 409 `authorization-failed`
whose detail is the failure's classified reason. Poll takes the reason from a
fresh read of the session; complete has no session to read and writes
`denied` only for an empty `code`, and no reason otherwise.

**The callback page.** The providers' redirect addresses point at a page of
the host's frontend. The page takes the callback's `state` and `code` and
calls the completion route of the group that began the authorization. The
route takes no `error` field: when the provider's callback carries an `error`
(the user refused on the provider's page), the page calls the route with an
empty `code`. An empty `code` is an ordinary call, not a bad request:
`Complete` is called with it, the session fails with `denied`, and the answer
is the 409 above with detail `denied`.

## The decision order

The order is part of the contract, and the first check that fails writes the
answer. `product.admit` runs it for every route, then the handler runs.

1. No identity: 401 with a `WWW-Authenticate` challenge naming the endpoint the
   route is mounted on.
2. Self-service group: a caller that is not a user account (its methods hold
   `client-secret` or `workload`, or its account comes from the static table)
   is a 403 `user-required`. A caller that is not an active member of the
   tenant the request resolved to is a 404 `not-found`; the membership is read
   through `authn.Memberships`, for the effective account, so an impersonating
   operator is judged as the impersonated member. An unreadable membership is
   503.
3. Self-service group, write route: an impersonating caller is a 403 of type
   `authn.ImpersonationRestrictedProblemType`. Reads stay allowed.
4. Write route: an actor whose self-registration has not proved an email
   address is a 403 of type `authn.ContactRequiredProblemType`; an unreadable
   state is 503. A service actor and an actor the signup read does not know are
   exempt.
5. Tenant group: `guard.Guard.RequirePermissionIn` asks for the route's
   permission in the domain of the path tenant and writes its own refusal. The
   self-service group never asks the guard.
6. A route that names a credential reads it and holds it to the group's scope
   (`guardCredentialRoute`).
7. A write route decodes and checks the body (a bad body is a 400 `invalid`
   before any audit row), writes the audit row and calls the core.

The tenant group is wrapped outermost by `speedhttp.TenantAdminRouteGuard`
(`GuardTenantAdmin`), which holds the path tenant to the tenant the request
resolved to and refuses the platform domain, both as a bare 404. A mount with
no such guard in the assembly is refused. A write by an impersonating operator
on the tenant group is not refused here; it is judged by the authn
impersonation rules and the audit row records it, and the credential's
`CreatedBy` is the impersonated account.

## Scope

`ownerInScope(g, caller, owner)` is the one rule: the tenant group takes an
owner with no user, the self-service group takes an owner whose user is the
effective caller. `credentialInScope` reads a credential and answers the
not-found fault when it is outside the scope; `listInScope` lists the group's
credentials with the group's owner as the query and drops any row outside the
scope the core returns. `groupOwner` is the owner a group creates under.

## Audit

Every write lands one mandatory `success` row before the action. If it cannot
be written the answer is 503 and the action does not happen; the cause goes to
the log only. A write the core refuses after that is closed with a best-effort
`failed` row that carries the same `action_id`.

| Action | Route |
|---|---|
| `credential.admin.credential.create` | `POST /` |
| `credential.admin.credential.replace` | `PUT /:id/secret` |
| `credential.admin.credential.update` | `PATCH /:id` |
| `credential.admin.credential.disable` | `POST /:id/disable` |
| `credential.admin.credential.enable` | `POST /:id/enable` |
| `credential.admin.credential.delete` | `DELETE /:id` |
| `credential.admin.authorization.begin` | `POST /authorizations` |
| `credential.admin.authorization.complete` | `POST /authorizations/complete` and `POST /authorizations/:auth/poll` |
| `credential.admin.authorization.cancel` | `DELETE /authorizations/:auth` |

The descriptor declares all nine actions in its `audit.Vocabulary` under the
title keys `<action>.title`, and the message catalog carries the titles, the
two permission descriptions and the notification copy in zh-CN and en-US with
matching key sets. The audit object is `credential:<id>`; for begin it is the
credential being obtained, the generated identifier or the re-authorized
credential. Poll and cancel rows use `authorization:<session id>`. The
completion route's row has no object: before the call it knows only the
`state`, which no row may hold.

Poll writes one `complete` row before every `Poll` call. When `Poll` fails,
`ErrPending` for a session the provider has not completed included, a `failed`
row with the same `action_id` follows, so an unfinished poll leaves two rows
and a finished one leaves one. The other write routes close a refused call with
a `failed` row as the credential routes do, and a row that cannot be written is
a 503 with the core not called.

The detail keys are a closed set: `action_id`, `credential_id`, `session_id`,
`kind`, `owner` (`tenant` or `user`), `provider`, `flow` and `force` (`true` or
`false`). An empty fact is not written. The detail never holds a field value
or an authorization's state, code, device code or user code. `create` writes the credential's identifier
into the row before the core is called: the module generates it and hands it to
the core as `Spec.ID`.

## Errors

Every problem the module writes is RFC 9457. Its own types are
`urn:speed:credential:<code>`. The mapping from the sentinels of `pkg/credential`
is a table in `errors.go` that covers all nineteen of them, wrapped or not; the
fault never carries the text of the error, and an error the table does not cover
is a bare 500 whose cause goes to the log. The table is read in order and the
first match wins: an error for a reused ID satisfies both `ErrIDTaken` and
`ErrInvalidSpec`, so the `ErrIDTaken` row stays before the `ErrInvalidSpec` row.
The route always generates the ID, so that error reaches a client only if the
core is called with a given ID another way; the code `id-taken` is not in the
OpenAPI declaration.

| Sentinel | Status | Code |
|---|---|---|
| `ErrNotFound`, `ErrNotPermitted`, `ErrUnavailable` | 404 | `not-found` |
| `ErrInvalidUse`, `ErrInvalidSpec`, `ErrUnknownKind`, `ErrUnknownKey` | 400 | `invalid` |
| `ErrNameTaken` | 409 | `name-taken` |
| `ErrIDTaken` | 409 | `id-taken` |
| `ErrInUse` | 409 | `in-use` |
| `ErrQuotaExceeded` | 409 | `quota-exceeded` |
| `ErrAccountChange` | 409 | `account-changed` |
| `ErrPending` | 409 | `authorization-busy` |
| `ErrAuthFailed` | 409 | `authorization-failed` |
| `ErrAddressNotAllowed` | 502 | `address-not-allowed` |
| `ErrUpstream`, `ErrRejected`, `ErrBadParams` | 502 | `upstream` |
| `ErrUnsupported` | 501 | `unsupported` |

`authorization-failed` is the one fault with a detail: the classified reason of
the failure (see "Authorizations"), empty when there is none to show.

Two further codes belong to the access decision: `user-required` (403) and
`not-found` (404) for a caller that is no member. A 401, a guard refusal, a
bare 404 from the path-tenant layer and a 503 carry no type of this module.

The platform error catalog in `web/packages/i18n` carries copy for each of
these codes, and `tools/check_platform_errors.py` holds the Go constants and
the catalog to one another.

## Configuration

- **`credential.admin.endpoints`** (configuration, a list of strings, required):
  the endpoints both groups are mounted on, by the names the entry point's own
  configuration gives them. There is no default. It holds concrete names only,
  never `*`. An empty list, a name written twice, an empty name and `*` are
  `authn.ErrInvalidConfig`.

At startup, for every endpoint named:

- a name the entry point does not declare is `authz.ErrUnknownEndpoint`;
- an endpoint that `tenant.EndpointTenancy.ResolvesTenant` does not report as
  guarded by tenant resolution is `authn.ErrInvalidConfig`, because a request on
  it names no tenant;
- an endpoint that `authn.ScopeGuard.Covers` does not report as guarded by the
  tenant admission layer is `authn.ErrInvalidConfig`, because any signed-in user
  could otherwise create credentials in any tenant on it.

A missing HTTP entry point is `authz.ErrNoRouter`. A missing
`speedhttp.TenantAdminRouteGuard` refuses the mount.

**Deployment constraint, not detected.** The self-service group's path carries
no tenant, so the tenant must come from a request header or a subdomain on the
endpoint it is mounted on. An endpoint whose tenant resolution takes the tenant
from the path cannot carry the self-service group. No capability reports how an
endpoint resolves the tenant: `EndpointTenancy` says only whether the endpoint
is guarded, so the module cannot check this and does not. The operator must not
list such an endpoint in `endpoints`.

The module requires `credential.Credentials`, `credential.Authorizer`,
`guard.Guard`, `authn.SignupVerification`, `authn.ScopeGuard`,
`authn.Memberships`, `tenant.EndpointTenancy`, `audit.Audit` and
`config.Reader`. It takes up the HTTP entry point, the `TenantAdminRouteGuard`,
`authz.Gate` and the logger in `Init`. Its optional dependencies are the logger
and the five the owner notifications use: `event.Bus`,
`notification.Dispatcher`, `tenant.Catalog`, `i18n.Resolver` and
`i18n.Localizer`. No route depends on any of them.

## Owner notifications

The descriptor declares two `notification.TypeSpec` resources, in the group
`credential` (title key `credential.admin.group.credential`), with the in-app
channel as the default and `Unsubscribable` set:

| Constant | Type | Event | Parameters |
|---|---|---|---|
| `NotificationInvalidated` | `credential.admin.credential.invalidated` | `credential.EventCredentialInvalidated` | `name`, `reason` |
| `NotificationExpiring` | `credential.admin.credential.expiring` | `credential.EventCredentialExpiring` | `name`, `deadline` |

The parameters are the whole of `RecipientVisibleParams`. The message catalogs
carry `title`, `in_app.title` and `in_app.body` for each type, the group title,
and the three phrases `<invalidated type>.reason.rejected`, `.logged-out` and
`.expired`. The copy carries no secret and no page link, because the module has
no page.

`subscribeNotifications` runs in `Init`. It subscribes both events under the
subscription name `ModuleName` only when `event.Bus`, `notification.Dispatcher`,
`tenant.Catalog` and `i18n.Resolver` are all delivered; when any is missing it
subscribes nothing and logs one `Info` line naming what is missing.
`i18n.Localizer` does not gate the subscription: without it the invalidation
reason is sent as the event's own reason string instead of a translated phrase,
and so is a reason outside the three the catalog covers.

A handler (`onInvalidated`, `onExpiring`) always returns nil, so the bus never
redelivers; every failure is logged and the notice is dropped. Its steps:

1. Decode the payload. An undecodable payload, an empty credential identifier
   or an empty event tenant ends the handler silently.
2. Enter the event's tenant through `tenant.Catalog.Enter` (a tenant that
   cannot be entered logs `Warn`), and read the credential in that context
   (`ErrNotFound` ends silently, any other error logs `Error`).
3. Find the recipient. For a user-level credential it is `Owner.User`, with no
   membership check, because the core deletes the credential when the member
   leaves. For a tenant-level credential it is `CreatedBy`, and only while
   `authn.Memberships` reports that account as an active member of the tenant:
   an empty or unparsable `CreatedBy`, no membership and a suspended membership
   send nothing and log `Debug`; a membership that cannot be read sends nothing
   and logs `Error`.
4. Take the recipient's language from `i18n.Resolver.LocaleFor` and dispatch
   with `OccurrenceID` set to the event's identifier, so the notification
   module deduplicates a redelivered event. A failed dispatch logs `Error`.

A failure these steps log at `Warn` or `Error` is logged at `Debug` instead
once the delivery context is canceled, as the event bus's Stop cancels it
(`stopLevel`); a passed deadline, or a cancellation error under a live
context, keeps its level (`TestACancelledNotificationFailureIsLoggedAtDebug`).

The log lines carry the type, the tenant, the credential identifier and the
cause, and never the recipient. The parameters carry the credential's name
and the reason or deadline (a UTC `time.Time`) and nothing else.

## Seams the routes attach to

The routes of both groups share the pipeline below. Its names and behavior are
not to change as routes are added.

```go
func (p *product) guardRoute(g group, write bool, next gin.HandlerFunc) gin.HandlerFunc
func (p *product) guardCredentialRoute(g group, write bool, next gin.HandlerFunc) gin.HandlerFunc
func ownerInScope(g group, caller authn.AccountID, owner credential.Owner) bool
func (p *product) credentialInScope(ctx context.Context, cl caller, id string) (credential.Credential, error)
func (p *product) listInScope(ctx context.Context, cl caller, kind string) ([]credential.Credential, error)
func groupOwner(g group, caller authn.AccountID) credential.Owner
func callerFrom(ctx context.Context) (caller, bool)
func scopedCredentialFrom(ctx context.Context) (credential.Credential, bool)
func (c caller) account() authn.AccountID
func (c caller) owner() credential.Owner
func withRealm(endpoint string, handler gin.HandlerFunc) gin.HandlerFunc
func failureOf(logger *slog.Logger, op string, err error) error
func userRequired() error
func (p *product) auditAllowed(ctx context.Context, r auditRow) error
func (p *product) auditFailed(ctx context.Context, r auditRow)
func (p *product) audited(ctx context.Context, r auditRow, do func() error) error
func (p *product) carryOut(ctx context.Context, row auditRow, op string, call func() error) error
func (p *product) sessionInScope(ctx context.Context, cl caller, id string) (credential.AuthSession, error)
func authorizationFailed(reason string) error
```

- **Access.** `guardRoute` runs steps 1 to 5 of the decision order and puts the
  `caller` in the request context; read it with `callerFrom`. `guardCredentialRoute`
  adds step 6 for a path that names a credential and puts the scoped credential in
  the context for `scopedCredentialFrom`. `routeOf` picks between them by whether
  the path contains `/:id`; a route whose path names an authorization session
  (`:auth`) uses `guardRoute` and holds the session itself to the group.
- **Scope.** `ownerInScope` takes any `credential.Owner`, so it holds a
  credential, a session's `AuthSession.Owner` and a re-authorization's target
  credential to the same rule. `sessionInScope` applies it to a session and
  adds the expiry check. `caller.account()` is the effective account, the
  impersonated one when the request impersonates; `caller.owner()` is
  `groupOwner(group, account)`.
- **Errors.** `failureOf` leaves a `speedhttp.Fault` as it is, maps a sentinel
  through the table and turns anything else into a bare 500 with the cause in the
  log. The table already maps `ErrPending` and `ErrAuthFailed`; a route that needs
  more context on either builds its own fault over the mapping, as
  `authorizationFailed` does for the reason. `userRequired`,
  `notFound` and `invalidRequest` build the module's own faults.
- **Audit.** `auditAllowed` writes the `success` row and is the 503 gate,
  `auditFailed` writes the `failed` row linked by `action_id`, `audited` runs
  an action between them and `carryOut` adds the failure mapping. A row is an
  `auditRow` with an `auditDetail`; `newActionID` mints the link. The action
  constants `actionAuthBegin`, `actionAuthComplete` and `actionAuthCancel` are in
  `audit.go`.
- **Adding a route.** Declare the operation in `operations.go` and add it to
  `tenantOperations` or `selfOperations`, add its handler to `routes(g)` in
  `routes.go`, and regenerate the two OpenAPI fragments (see below). `mount` and
  `declareOpen` iterate `routes(g)`, so a route listed there is mounted on every
  configured endpoint, wrapped for the tenant group by the route guard, and
  declared open.

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make test-race
make lint
make check
```

CI runs the segments of `make check` as parallel jobs. On this module alone:

```
go -C pkg build ./credential/admin/...
go -C pkg vet ./credential/admin/...
go -C pkg test ./credential/admin/...
env -C pkg golangci-lint run ./credential/admin/...
```

The tests ask for no service and no environment. They hold the decision order,
the scope of each group, the route table and its mounting on guarded endpoints
without a path conflict, the authorization routes against a stub
`credential.Authorizer`, the audit rows around each write, the closed failure
mapping over all nineteen sentinels, the absence of any secret from responses,
logs and audit rows, the endpoint checks, the feature and permission
declarations, the notification types, subscriptions and recipient rules, the
message catalogs and the generated OpenAPI fragments.

## OpenAPI fragments

The module's two fragments are generated from the operation declarations in
`operations.go` and committed:

- `openapi/credential.admin.json`, the self-service group;
- `openapi/credential.admin.tenants.json`, the tenant group.

A test fails when a committed fragment differs from what the declarations
generate. Regenerate them after changing a declaration, then regenerate the
merged contract:

```
UPDATE_FRAGMENTS=1 go -C pkg test ./credential/admin -run TestTheFragmentIsGeneratedFromTheDeclarations
make api-docs
```
