# pkg/authn/token

The token module: the access tokens and the refresh tokens of the identity
system. An access token is a short-lived JWT signed with a key from the
configuration; a refresh token is an opaque random string whose digest is
stored in `authn_refresh_tokens`. Both are revoked through the login session
they name, so the token side has no revocation surface of its own.

The module `authn.token` delivers the token surface (`authn.Tokens`,
exclusively), the internal registration points `grant.Registrar` and
`bearer.Registrar` (both exclusively), and registers as a credential-verifying
backend for the bearer scheme (`authn.Verifier`, non-exclusively). It owns the
signing and verification key set, loaded from the files the configuration names,
and the refresh-token table; it publishes the public half of its keys as a JWK
set. Its token signing, verification and JWK marshaling go through the JOSE
library in `jose.go`.

This package holds the module registration, the configuration and settings
schemas, the key set with its startup validation and the JWK-set publication,
the access-token issuing path and the verifying backend, the refresh-token table
with its migration, rotation, reuse detection and sweep, revocation, the token
and revocation endpoints, the grant and bearer-prefix registration points, the
operations metric, and the cache-clearing event subscriptions.

The API is the package's godoc.

## Boundaries

- **`jose.go` is the one file in this package that imports the JOSE library,
  and it holds every signature a token's signing, verification or publication
  needs of the library.** The rest of the package reads a token through
  `signedToken` and builds a key set through `marshalJWKS`, so a change of
  library reaches one file. The workload verifier's `issuer.go` is the other
  non-test importer of the library in the tree. `deps_test` in the root
  package holds both importers and scans non-test files for
  `UnsafeClaimsWithoutVerification`. `pkg/go.mod` requires the library
  directly at or above v4.1.5, the version that fixes GHSA-6mp9-8xrw-74r4.
  `UnsafeClaimsWithoutVerification` never appears in a non-test file.
- **The key set is read from files at startup and never changes.** The
  startup validation is a closed set — the file reads and parses, the key's
  type agrees with its algorithm and the algorithm with
  `authn.token.algorithm`, an RSA modulus is at least 2048 bits, every kid is
  distinct, and at least one key exists — and a failure is `ErrInvalidKey`
  naming the file. A private key file other users can read is a `Warn`, not a
  failure. The `kid` is the key's RFC 7638 thumbprint, never a name from the
  configuration.
- **No signing key, refresh token, service secret or password reaches a log
  line, an error text, an event or a metric attribute.** A refresh token is
  held as its digest; the `spd_rt_` and `spd_cs_` prefixes let the log
  redactors recognise what must not be written.
- **The table is this module's.** `migrations/{postgres,sqlite}` hold the one
  migration that creates `authn_refresh_tokens`; `Start` probes the table and
  fails with `ErrNotMigrated` when it is absent, because `New` does not touch
  it (on a first start it is not there until the migration runs). Rows carry
  no foreign key; every time in them is UTC.
- **The issuer and the audience default off the gateway's address.** When
  neither is configured, `authn.token.issuer` takes
  `authn.gate.mount.public-url` and the audience takes the issuer, so an
  assembly that names neither still issues tokens a verifier can compare. An
  audience that resolves empty is `ErrInvalidConfig`.
- **The token's `amr` selects the row it must name, and a service token needs
  the grant.** A client-secret token's `sid` must name a `service` row, and a
  workload token's a `workload` row; a service token is denied while the sealed
  grant table holds no `client_credentials` handler, whatever `check-session`
  says, and a service token with no bound tenant is denied in both
  `check-session` modes. Its principal takes the bound tenant from the session
  row, or from the `tenant` claim when `check-session` is off. A workload principal takes the
  workload method alone, a single factor, the row's exchange time, the account's
  attributes over the row's `authn.workload.*` entries and the row's bound
  tenant; with `check-session` off it takes the token's facts and reads the
  bound tenant from the `tenant` claim. Revoking such a token revokes its own
  row.
- **`check-session` is a setting, declared here and read before the session
  step of every verification.** It defaults to `true`; `false` is the relaxing
  value, so the `settings.changed` subscriber writes a `Warn` and a best-effort
  `authn.settings.relaxed` audit row naming the key and the direction
  (`relax.go`). A process that starts with the switch already off writes the
  same `Warn`. The signing key file is `Sensitive` and carries no command-line
  flag. The config schema no longer carries `check-session`: a config file naming
  it fails startup as an unknown key.
- **The routes are declared as HTTP operations, and the fragment is generated
  from the declarations.** `operations.go` declares the key set, the token
  endpoint and the revocation endpoint — method, path relative to the API root,
  summary, description, form body and responses — and binds each handler's
  input and answer types. All three are `ReplyOperation`s: the key set answers
  `application/jwk-set+json`, and the two POST endpoints answer the RFC 6749
  §5.2 JSON body on failure rather than the entry point's problem document.
  `openapi/token.json` is a build product of the same declarations, generated
  by `pkg/internal/openapigen`, never written by hand. The mounter takes each
  route's path from its declaration, so the fragment and the registration
  cannot drift.
- **The two POST endpoints read their form the way RFC 6749 and RFC 7009 fix
  it, not the way the entry point binds a form.** Before the binding runs, the
  route reduces the body to the declared form fields: the body is capped at 8 KiB,
  a body that is not a urlencoded form reads as no form, an extra parameter is
  ignored and a repeated key keeps its first value. A usable
  `Authorization: Basic` header is extracted once together with the form's
  `client_id` and `client_secret`; the endpoint's typed input sees the
  extracted credential, while a registered grant's `Form` stays the body's own
  fields. The entry point's binding would refuse an unknown key with a problem
  document, which an OAuth client sending `token_type_hint` or `scope` could
  not read, and the answer has to stay the RFC 6749 §5.2 body.
- **A bearer credential with a registered prefix goes to its registrant before
  any JWT parsing.** The module provides `bearer.Registrar` exclusively from
  `pkg/authn/internal/bearer`; a module declares it in `Requires` and calls
  `HandlePrefix` in its `Init`, and `Start` seals the table. `HandlePrefix`
  panics outside the window `Migrate` opens, on a duplicate, when one prefix is
  a prefix of another, and on a prefix outside
  `^[a-z][a-z0-9]*(_[a-z0-9]+)*_$`. `Verify` checks the 8192-byte limit first,
  then hands a credential with a registered prefix whole and unchanged to its
  handler, with the peer address as `ClientInfo.IP` and an empty user agent;
  the credential never enters JWT parsing. The handler's `Presented` skips the
  JWT steps for the account snapshot (the account must be `Active`) and the
  session step (with `check-session` on, the row must be active, a `service`
  row, the presented account's, and carry the presented bound tenant), and
  builds the `[client-secret]`, single-factor principal with `AuthTime` the
  request time and the bound tenant from the row (or `Presented.BoundTenant`
  when `check-session` is off). `authn.ErrTokenInvalid` denies at Info,
  `authn.ErrUnavailable` is unavailable at Warn, any other error is unavailable
  at Error; a handler that returns no error with an empty account, session or
  bound tenant is the same defect. A credential without a registered prefix
  never reaches a handler, a read before the seal dispatches nothing, and with
  no registrar a `spd_cs_` credential is an invalid access token. The dispatch
  records nothing in `authn.token.operations`, and no credential reaches a log
  line.
- **The grant registration point takes other modules' grants in a window that
  spans `Init`.** The module provides `grant.Registrar` exclusively from
  `pkg/authn/internal/grant`: a module declares it in `Requires` and calls
  `Handle` from its own `Init`; `Start` seals the table, and `Grants` then
  answers the built-in `refresh_token` and the registered names in ascending
  order. `Handle` panics outside that window, on a duplicate, on a built-in name
  (`refresh_token`) and on a name outside the three grant constants
  (`authorization_code`, `client_credentials`, the token-exchange URN);
  `client_credentials` is registrable and has no built-in implementation. A
  registered grant receives the request's client authentication in `ClientID`
  and `ClientSecret`: a usable `Authorization: Basic` header wins over the
  form's `client_id` and `client_secret`, else the form's, else empty; `Form`
  stays the body's declared fields only, first value of each and never the
  Basic header's, and the endpoint does not check the credentials. A handler's error maps
  by sentinel: `grant.ErrInvalidClient` and `authn.ErrThrottled` answer 401
  `invalid_client` with the Basic challenge, the throttled one adding
  `Retry-After` in whole seconds rounded up; `ErrSessionRevoked` and
  `ErrInvalidGrant` answer `invalid_grant`; the module writes the reply, maps
  the remaining errors as the design states, and records `authorization-code`,
  `token-exchange` or `client-credentials`.
- **The key set is public; every other response is not.** `GET B/jwks.json`
  is registered through `mount.Public` and writes its own
  `Cache-Control: public, max-age=300` over the mounter's `no-store`, because
  its body holds no secret and its lifetime is the wait a key rotation counts
  on.
- **A bound tenant is written as the `tenant` claim, and only there.** The
  name is reserved, so a `ClaimsContributor` returning it fails the issue.
  `Issue` refuses with `ErrInvalidArgument` a client-secret or workload method
  set without a bound tenant, a bound tenant that accompanies an impersonation
  or an actor, and one that is not tenant-shaped; a client-secret method set
  with a tenant-shaped bound tenant is accepted, and a contributor reads the
  issue's `BoundTenant` off the principal it is handed. With the session step
  on, verification refuses a token whose `tenant` claim differs from the
  session row's bound tenant, one side empty included; with the step off, the
  claim is the identity's bound tenant.
- **A refresh request is checked against the client the session was approved
  for.** The `refresh_token` grant passes the form's `client_id` to an internal
  variant of `Refresh`; a session that records a client and a request naming a
  different non-empty one is refused `ErrInvalidGrant` before the token is
  consumed, and a rotated or grace-sibling token carries the session's client as
  its `client_id` claim. `Tokens.Refresh` keeps its signature and names no
  client, so a session without a client and a request without one both skip the
  check.
- **The refresh-token credential format and the stable names are a closed set.**
  The claim names, the `typ` value, the routes, the two token prefixes and the
  JWKS content type are written down by a reader outside the module; a change to
  one is a breaking change.
- **A setting moved toward more lenient is visible after the fact, never
  blocked.** The subscription to `settings.changed` writes a `Warn` and a
  best-effort `authn.settings.relaxed` audit row naming the key and the
  direction and no value; the settings it watches are `access-ttl`, `leeway`,
  `refresh-idle-ttl` and `refresh-grace`, each relaxing in the `increase`
  direction (`relax.go`, `TestEachWatchedSettingThatRelaxesWritesAWarnAndAnAuditRow`).
- **The descriptor declares the audit vocabulary of the refresh-token reuse
  rows this module writes.** Its `audit.Vocabulary` names
  `authn.token.refresh-reuse` under `<action>.title` and the outcome
  `detected` (kind `other`) under `authn.token.outcome.detected`, which this
  module's catalog carries in zh-CN and en-US; `authn.authorize` declares
  `detected` under the same key. `authn.settings.relaxed` and its outcome
  `relaxed` are declared by `authn.account`, not here.

## Running it

From the repository root, over every module in the workspace:

```
make build
make test
make lint
make check
```

CI runs the segments of `make check` as parallel jobs.
To run this package alone, from `pkg/`:

```
go test -race ./authn/token/...
```

The fragment is regenerated after a change to the operation declarations:

```
UPDATE_FRAGMENTS=1 go -C pkg test ./authn/token -run TestTheFragmentIsGeneratedFromTheDeclarations
```

Without the variable the same test is the drift gate; `make check` runs it.
