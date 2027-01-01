# pkg/http/egress

The importable restricted outbound `http.Client`, for code the Go internal rule
does not admit to `pkg/internal/egress`: a product, or a host module under
`starters/`, sending a request whose destination an outside party decides.

It holds no rule of its own: `New` maps `Options` onto the shared unit's
options and returns the shared unit's client, and the four sentinels are the
shared unit's own values, so `errors.Is` matches either name. The address
rules, the body cap, the redirect policy and their tests live in
`pkg/internal/egress`, whose `AGENTS.md` carries the boundaries.

## Boundaries

- **The surface is chosen, not mirrored.** `Options` and `Redirect` are this
  package's own types, so a field added to the shared unit reaches a product
  only when it is added here too. `Permitted`, `PermittedBy` and
  `RootCAsFromFile` stay internal.
- **The zero `Options` is the client speed's own modules use:** public unicast
  destinations only, a 1 MiB body cap, no redirect followed.
- **speed's own modules keep importing the shared unit.** This package is for
  callers outside the `pkg` module.
- **No module is registered, and `pkg/http`'s dependency budget does not
  grow:** the shared unit imports the standard library only.

## Running it

```
go -C pkg test ./http/egress/...
env -C pkg golangci-lint run ./http/egress/...
```
