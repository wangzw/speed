# pkg/authn/authorize

`authn.authorize` makes the system an OAuth authorization server for public
clients. It resolves a client, checks its redirect URI, writes a pending request
to the key-value store, takes the user's decision through the consent API, and
redeems the authorization code at the token endpoint into a `token` session. It
delivers no capability: it mounts routes and registers the `authorization_code`
grant on the token endpoint's registration point. It issues no ID token, holds
no session or token of its own, and takes no scope.

The API is the package's godoc.

## Boundaries

- **The client comes from the registered list, or with the switch on, from its
  own metadata document.** `clients.go` holds the registered source and the
  redirect match; an id that does not hold wraps `authn.ErrClientUnknown`.
  `cimd.go` holds the document source: with
  `authn.authorize.client-metadata` true, an https client id with a path, no
  dot segment and no fragment marker is fetched through the restricted
  `pkg/internal/egress` client, held to the document rules, and cached on the
  module instance. A document that does not hold is an unknown client, not an
  outage. The redirect comparison is exact except for a loopback URI, which
  ignores the port; nothing is normalised, so case, a trailing slash and a
  percent-encoding difference are differences.
- **The two metadata documents are root-path routes, not operations.** `Init`
  takes up `http.Router` and `authn.Gate`, registers `GET
  /.well-known/oauth-authorization-server<issuer path>` and the two
  `/.well-known/oauth-protected-resource` routes on `Mounter.Endpoint()`, and
  exempts each in the same loop. `grant_types_supported` comes from
  `grant.Registrar.Grants()` and the client-metadata switch from the setting,
  both read per request; `token_endpoint_auth_methods_supported` is `none`
  always, followed by `client_secret_basic` and `client_secret_post` only when
  `Grants()` holds `client_credentials`; the protected-resource document answers
  only an address within the audience.
- **The document cache and fetch pool are the instance's.** One URL is fetched
  once at a time and at most eight fetches run at once; a full pool counts as
  not fetchable. A successful document is cached for its `max-age` clamped to
  between one minute and one hour, five minutes without a header; a failure is
  never cached. The cache holds at most 1024 documents: a write first drops the
  expired entries, and a document that does not fit answers its request without
  being stored.
- **A code record only moves by compare-and-swap, and a swap keeps its expiry.**
  The pending request is claimed by a swap to a tombstone because the key-value
  contract has no compare-and-delete; a second taker loses. The code record's
  phases are `issued`, `exchanging`, `redeemed`, `reused` and `spent`. A lost swap
  is re-read until the record reaches a settled phase.
- **A dependency that cannot answer is a refusal, never a pass.** A key-value
  store that cannot be read answers `authn.ErrUnavailable`; the routes map it to
  the answer their design states. The module never falls back to a path that does
  not use the store.
- **The consent routes need a browser session and are not impersonable.** The
  identity's session is read through `Sessions.Status`; a token, service or
  impostor session is refused. Approval reads the account's memberships and, when
  a tenant is chosen, resolves it through the optional `TenantDirectory` and
  confirms it through `Memberships.IsMember`.
- **The code grant builds its own session and token; it records no operation
  metric.** The token endpoint counts the operation. A failed best-effort audit
  write anywhere in the module (a consent decision, a code-reuse row, the
  relaxed-setting watch) adds one to `authn.audit.write-failures` with
  `mandatory=false`, except a relaxed-setting write that fails after the
  subscriber's context was cancelled, which is logged at Debug and not counted
  (`docs/design/modules/authn/design-authn-failure.md`). A second redemption
  revokes the first session with `authn.ReasonCodeReuse`; a session whose token
  could not be issued is revoked with `authn.ReasonIssueFailed`. Errors leave
  through the grant sentinels only.
- **The settings are optional.** Without a settings store each takes its
  declared value. `authn.authorize.consent-path` cannot fall back when it is
  present and unusable: a page the module cannot name is no place to send the user
  agent, so the authorization surfaces answer a problem document instead.
- **No package of this directory imports `pkg/tenant`.** Tenant identifiers and
  names move through the root package's `TenantNameResolver` and
  `TenantDirectory` seams.
- **The descriptor declares the audit vocabulary of the authorization rows
  this module writes.** Its `audit.Vocabulary` names
  `authn.authorize.decide` and `authn.authorize.code-reuse` under
  `<action>.title`, and the outcomes `approved` (kind `success`) under
  `authn.authorize.outcome.approved` and `detected` (kind `other`) under
  `authn.token.outcome.detected`, borrowed from `authn.token`, which carries
  its title; the module's catalog carries the titles it owns in zh-CN and
  en-US. `authn.settings.relaxed` and its outcome `relaxed` are declared by
  `authn.account`, not here.

## How to run it

```
go -C pkg test ./authn/authorize/...
go -C pkg test -race ./authn/authorize/...
env -C pkg golangci-lint run ./authn/authorize/...
```

The unit cases bring up their own in-memory key-value store and mount the routes
through `mounttest.Mounter`; they ask for no external service.
