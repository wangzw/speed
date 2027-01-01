# pkg/internal/egress

The restricted outbound `http.Client`. Every server-side request whose
destination an outside party chooses goes through it: the URL a tenant
administrator typed in, the addresses a discovery document or a metadata file
leads to, the endpoints of a configured provider. Such a request is the shape
of server-side request forgery, so the client judges every connection attempt
on the address actually connected to, speaks https only, follows no redirect
unless told to follow same-origin ones, caps a response body, uses no proxy and
never switches certificate verification off. The package documentation
(`doc.go`) carries the rules and the special-purpose blocks; this file carries
the boundaries.

It registers no module, delivers no capability and takes part in no lifecycle
stage.

## Boundaries

- **It sits here, outside a capability directory, because two capability
  directories use it.** `pkg/authn` and `pkg/credential` both build clients from
  it. A package under `pkg/authn/internal` cannot be imported from
  `pkg/credential`, while `pkg/internal` is visible to both. A caller that builds
  a client of its own for such a URL, instead of calling this unit, is the shape
  to reject. `pkg/http/egress` forwards to it for code outside the `pkg` module,
  so a rule changed here changes that public client too.
- **No module is registered here, and no trace or log wrapper is offered.** A
  caller that carries the trace across the hop wraps `client.Transport` from
  outside, and a caller that records each exchange adds its own `log.Transport`
  inside that. The judgement of the address is in the dialer and the scheme and
  body checks are in the transport the wrapper delegates to, so the wrapper
  changes none of them.
- **The default is the production client.** The zero `Options` refuses every
  address that is not public unicast, loopback and private ranges included.
- **The body cap and the redirect policy keep that client at their zero
  values.** A zero `MaxBodyBytes` caps a body at 1 MiB and the zero `Redirect`
  follows nothing. `RedirectSameOrigin` follows a redirect only within the
  origin of the call's first request (the scheme; the host, its ASCII letters
  compared without regard to case and every other byte as it is; the port, a
  missing one read as the scheme's default), at most ten in a call; every
  request it makes meets the same dial judgement, scheme check and cap. A
  negative cap or an undeclared policy panics in `New`.
- **`AllowLoopback` opens loopback and nothing else.** It admits `127.0.0.0/8`
  and `::1`, for development against a provider on the same machine.
- **`AllowPrivate` opens the private ranges, and only those.** It admits
  `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`,
  `127.0.0.0/8`, `fc00::/7` and `::1/128`, so it contains the effect of
  `AllowLoopback`; with both set the client admits the union, which is the set
  `AllowPrivate` alone admits. The whole link-local range (`169.254.0.0/16`
  and `fe80::/10`, which holds the common cloud metadata address
  `169.254.169.254`), unspecified, multicast, documentation, reserved and every
  other special-purpose block stay refused. The ranges are written in six
  places that change together: the `Options.AllowPrivate` field comments here
  and in `pkg/http/egress`, `doc.go`, the table `privateBlocks` in
  `address.go`, this file, and the configuration section of
  `docs/design/modules/credential/design-credential.md`.
- **A few cloud metadata hosts inside the opened ranges stay refused, and the
  list is not complete.** Some platforms put their metadata endpoint in
  `100.64.0.0/10` or `fc00::/7`, which `AllowPrivate` opens, so the table
  `cloudMetadataHosts` in `address.go` is checked first and refuses each listed
  host while its neighbours in the same range stay open. An entry is a single
  host that the platform's own documentation names, with its source here; an
  address no documentation states is not listed. A metadata endpoint that is not
  in the table is outside what `AllowPrivate` guarantees, so a provider declared
  to live on an internal network can reach it. The hosts are written in five
  places that change together: the table, the cases of
  `TestAllowPrivateStillRefusesKnownCloudMetadataHosts`, the list in `doc.go`,
  this list, and the configuration section of
  `docs/design/modules/credential/design-credential.md`, which names the
  platforms.
  - `100.100.100.200`, Alibaba Cloud ECS:
    <https://www.alibabacloud.com/help/en/ecs/user-guide/view-instance-metadata>
  - `fd00:ec2::254`, AWS EC2 (IPv6 endpoint):
    <https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-data-retrieval.html>
  - `fd20:ce::254`, Google Compute Engine (IPv6-only instances):
    <https://docs.cloud.google.com/compute/docs/metadata/querying-metadata>
  - `fd00:c1::a9fe:a9fe`, Oracle Cloud Infrastructure (IPv6-only VNICs):
    <https://docs.oracle.com/en-us/iaas/Content/Compute/Tasks/gettingmetadata.htm>
- **An address written inside another form is judged by what it wraps, and
  `AllowPrivate` does not open it.** An IPv4-mapped address (`::ffff:a.b.c.d`)
  is unmapped first and follows the native IPv4 address, so `::ffff:10.0.0.1`
  is admitted under `AllowPrivate` and refused by default. A private or
  loopback address inside NAT64 (`64:ff9b::/96`) or 6to4 (`2002::/16`) stays
  refused: the option opens addresses the host connects to directly, and the
  embedded form says nothing about where a translator or relay sends the
  packet. A public address inside either form is judged as public. Teredo and
  `64:ff9b:1::/48` are refused outright.
- **`Permitted` keeps its meaning: public unicast, plus loopback with the one
  boolean.** It does not know `AllowPrivate`; the judgement of a client with
  that option is the unexported `admit`, which `Permitted` calls with the
  option off.
- **`PermittedBy` judges an address by a whole `Options`, exactly as a client
  built with them judges it at connection time.** It is for a caller that
  wants to refuse a configured address with a clear error before connecting,
  such as the credential manager checking a provider's endpoints. It calls
  `admit` as the connection-time judgement does, so the rule is written once,
  and the connection-time judgement remains the defence.
- **The options are a caller's declaration, not this unit's decision.** The
  authn configuration items (the `allow-loopback` items and
  `authn.sso.allow-private-egress`) feed `AllowLoopback` only and never
  `AllowPrivate`; `AllowPrivate` is for a credential provider declared to live
  on an internal network. A caller maps its own configuration onto the option
  and never widens it for a request it was not declared for.
- **The four sentinels are part of the contract.** `ErrDestinationDenied`,
  `ErrSchemeNotHTTPS`, `ErrBodyTooLarge` and `ErrRedirectRefused` are visible
  to every caller, and each caller decides how to answer them.

## Running it

On this package alone, inside the `pkg` module:

```
go -C pkg vet ./internal/egress/
env -C pkg golangci-lint run ./internal/egress/...
go -C pkg test ./internal/egress/ -run '^(TestAllowPrivatePermitsPrivateRanges|TestAllowPrivateStillRefusesLinkLocal|TestAllowPrivateStillRefusesKnownCloudMetadataHosts|TestAllowPrivateStillRefusesTheRestOfTheSpecialBlocks|TestAllowPrivateOffByDefault|TestAllowPrivateReachesLoopbackThroughNew)$'
go -C pkg test ./internal/egress/ -run '^(TestPermittedAgainstTheAddressTable|TestTheLoopbackSwitchAdmitsLoopbackAndNothingElse|TestTheLoopbackSwitchChangesNothingButLoopback|TestTheDevelopmentSwitchDoesNotOpenAnythingButLoopback|TestTheConnectionTimeJudgement)$'
go -C pkg test ./internal/egress/ -run '^(TestPermittedByFollowsTheConnectionJudgement|TestPermittedByRefusesMetadataHosts)$'
go -C pkg test ./internal/egress/ -run '^(TestTheBodyCapFollowsTheOption|TestCappedBodyTakesTheLargestLimit|TestInvalidOptionsPanic|TestRedirectPolicies|TestTheOriginComparison|TestASameOriginHopIsJudgedAtItsConnection)$'
```

The first test command covers `AllowPrivate`, the second the loopback switch and
`Permitted`, the third `PermittedBy`, the fourth the body cap and the redirect
policy. The package's own cases need nothing beyond the Go toolchain: the
servers are `httptest` servers on the loopback interface, and an address that is
not loopback is read through the connection-time hook without a connection
being made.
