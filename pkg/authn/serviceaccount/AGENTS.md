# pkg/authn/serviceaccount

The optional service-account module `authn.serviceaccount`: building service
accounts, issuing, listing and revoking their secrets, serving the secret's two
uses (`client_credentials` exchange and direct bearer presentation), and
mounting the platform and tenant management routes.

## What it delivers

- `ModuleName = "authn.serviceaccount"`, also the configuration namespace and
  the static feature name. `Module()` requires the database, mounter, accounts,
  account administration, memberships, sessions, tokens, throttle, signup
  verification, audit, `grant.Registrar` and `bearer.Registrar`, and optionally
  `settings.Store`, `event.Bus`, `log.Logger` and the clock; it delivers
  `authn.ServiceAccounts` exclusively and `authn.AccountLifecycle`
  non-exclusively; it declares the two OpenAPI specs, the static feature, the
  config and settings schemas and the `authn_service_secrets` migrations.
- `accounts.go` implements `ServiceAccounts`: `CreateServiceAccount` and the
  create route share the unexported `createWithID`, which trims the display
  name and calls `AccountAdmin.Create` with the pre-generated id and the
  owning tenant's active admin membership in the same transaction;
  `ServiceAccount` reads one account and its exactly one membership (a missing
  account, tombstone or non-service account is `ErrAccountNotFound`, a service
  account without exactly one membership is `ErrUnavailable` and logs an
  Error); `TenantServiceAccounts` pages by account id using
  `Memberships.Members` with `KindService`; secrets carry `issued_by`, never
  plaintext, and `RevokeServiceSecret` revokes the service session after the
  row commits, returning `ErrCleanupIncomplete` on a failed session revocation
  and completing on retry.
- `store.go` mints a secret as `spd_cs_` plus 32 random bytes in unpadded
  base64url, stores only its SHA-256 hex digest, looks active rows up by digest
  and touches `last_used_at` at most once a minute per secret with a Warn on
  failure. `sweep.go` deletes rows past `secret-retention` in batches of at
  most 1000, revoking each row's service session first and leaving a row whose
  revocation fails for the next hourly round. `AccountDeleted` and the
  `authn.account.deleted` subscription delete every secret row of the account
  idempotently.
- `config.go` reads `authn.serviceaccount.secret-uses` (primary source only:
  absent accepts both `exchange` and `direct`, an explicit empty list accepts
  neither, another value is `ErrInvalidConfig`), and declares the global
  settings `secret-max-ttl` (0 or 1h to 87600h) and `secret-retention` (1h to
  8760h). Reading session and MFA settings shares the same defaulting reader.
- `routes.go`, `routes_accounts.go` and `routes_secrets.go` mount the eighteen
  operations of both groups. Ownership, the `system` tenant refusal, the
  `Decider` (absent refuses all), impersonation, signup gate, fresh local
  multi-factor step-up for delete/status/issue/revoke, the optional
  `ServiceSecretPolicy` (absent refuses issuance with `secret-escalation`) and
  mandatory-before-action audit follow the design's order; platform-group audit
  rows carry detail `tenant = system`, tenant-group rows rely on the request
  context's tenant. Views are built field by field; the secret view never
  carries a secret value and absent issuer names follow the invitation view's
  rules.
- `exchange.go` serves `grant.ClientCredentials` when `exchange` is accepted;
  `serviceaccount.go`'s `registerHandlers` registers it during `Init`. It
  authenticates against active secret rows in constant time, throttles by
  presented `client_id` under `ScopeClient`, uses `Sessions.ForCredential` with
  the owning tenant (re-reading the row to close the revocation race), issues a
  `[client-secret]` single-factor token bound to that tenant, and writes
  best-effort `authn.secret.exchange` audit rows for accepted exchanges and
  refusal outcomes `success`, `invalid`, `throttled` and `revoked`; refusals
  from an unavailable dependency write none.
- `present.go` serves the `spd_cs_` prefix handler that `serviceaccount.go`'s
  `registerHandlers` registers through `bearer.Registrar.HandlePrefix` when
  `direct` is accepted: it checks shape, reads the active secret row on every
  request, caches account/session/tenant in a bounded per-replica cache for
  `authn.session.check-ttl`, and records
  `authn.serviceaccount.presentations` outcomes `ok`, `invalid` and
  `unavailable`.

## Boundaries

- No package of this directory imports `pkg/tenant` or `pkg/authz`. The system
  tenant's identifier comes from `authn.SystemTenant`, and a tenant's name is
  resolved through the optional `authn.TenantNameResolver` seam.
- A secret's plaintext appears only in the `CreateServiceSecret` return value
  and the issue route's answer; it never enters the database, audit row, log,
  metric or list answer.
- The module owns only `authn_service_secrets`; account, membership and session
  rows stay in their own modules. `AccountLifecycle` other than
  `AccountDeleted` returns nil.
- `authn.token` drops its built-in `client_credentials` grant; this module is
  its only implementation. The token module accepts a service token only while
  its sealed grant table holds this handler.
- **The descriptor declares the audit vocabulary of the rows this module writes.** The four `authn.account.*` actions are declared under the keys `authn.admin` carries the text for; `authn.secret.create`, `authn.secret.revoke`, `authn.secret.exchange` and the exchange outcomes `invalid` and `revoked` carry their titles in this module's catalog, in zh-CN and en-US.

## Running it

This directory is part of the `pkg` module:

```
go -C pkg test ./authn/serviceaccount/
```

Regenerate both fragments after changing the declarations:

```
UPDATE_FRAGMENTS=1 go -C pkg test ./authn/serviceaccount -run TestTheFragmentIsGeneratedFromTheDeclarations
```

`TestTheDescriptorDeclaresTheModuleSurface` holds the descriptor; `store_test.go`,
`routes_test.go`, `exchange_test.go`, `present_test.go` and `assembly_test.go`
hold the store, routes, both uses and the real-module assembly.
