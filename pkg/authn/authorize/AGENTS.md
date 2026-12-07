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

- **The client comes from the registered list.** `clients.go` holds the registered source and the redirect match;
  an id that does not hold wraps `authn.ErrClientUnknown`. The redirect comparison
  is exact except for a loopback URI, which ignores the port; nothing is
  normalised, so case, a trailing slash and a percent-encoding difference are
  differences.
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
- **The code grant builds its own session and token; it records no metric.** The
  token endpoint counts the operation. A second redemption revokes the first
  session with `authn.ReasonCodeReuse`; a session whose token could not be issued
  is revoked with `authn.ReasonIssueFailed`. Errors leave through the grant
  sentinels only.
- **The settings are optional.** Without a settings store each takes its
  declared value. `authn.authorize.consent-path` cannot fall back when it is
  present and unusable: a page the module cannot name is no place to send the user
  agent, so the authorization surfaces answer a problem document instead.
- **No package of this directory imports `pkg/tenant`.** Tenant identifiers and
  names move through the root package's `TenantNameResolver` and
  `TenantDirectory` seams.

## How to run it

```
go -C pkg test ./authn/authorize/...
go -C pkg test -race ./authn/authorize/...
env -C pkg golangci-lint run ./authn/authorize/...
```

The unit cases bring up their own in-memory key-value store and mount the routes
through `mounttest.Mounter`; they ask for no external service.
