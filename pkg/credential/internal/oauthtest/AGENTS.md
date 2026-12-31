# pkg/credential/internal/oauthtest

A fake OAuth 2.0 provider for tests: an https server on `127.0.0.1` whose
certificate a test certificate authority signs. It serves the authorization
code grant with PKCE, the device grant, the refresh grant, RFC 7009 revocation
and a userinfo endpoint, and it lets a test play the user: consent, refusal,
withdrawing a grant. Only tests import it.

## What the package holds

- **`WriteCA` and `CA`.** `WriteCA(dir)` generates the authority, writes its
  certificate to a file under `dir` and returns the file's path and the `CA`.
  `CA.Pool` returns a pool that trusts only that authority.
- **`New`, `Options` and `Provider`.** `New(t, ca, options)` starts a provider
  that closes when the test ends. `Options` sets the access token lifetime,
  whether a refresh rotates the refresh token, whether the revocation endpoint
  exists, whether the code and device grants return a refresh token, and a
  `BeforeToken` hook.
- **The addresses.** `Endpoints` returns the five addresses; the revocation one
  is empty unless `Options.Revocation` is set. `Entry(name, redirect)` returns
  one item of the `credential.manager` `providers` setting with the keys
  `name`, `auth-url`, `token-url`, `device-url`, `revoke-url` (only with
  revocation), `userinfo-url`, `client-id`, `client-secret`, `redirect-url`,
  `scopes` and `allow-private` (true). `ClientID` and `ClientSecret` are the
  credentials it accepts.
- **The user's side.** `Consent` and `ConsentURL` approve an authorization
  request for an account and return the code; `ConsentURL` takes the full
  address, checks `client_id`, `redirect_uri` and the S256 challenge, and binds
  the code to them. `ConsentDevice`, `DenyDevice` and `ExpireDevice` act on a
  device grant by its user code. `RevokeGrant` withdraws an account's grant:
  everything issued to it before the call stops working, and a consent given
  afterwards yields a grant that works.
- **Observation.** `TokenValid` answers for an access token or a refresh token.
  `Calls` counts requests at a path, `Revoked` lists the tokens the revocation
  endpoint received.
- **`BodyMarker`.** Every error response carries it as `error_description`,
  the 404 for a path the provider does not serve and the 405 for a method an
  endpoint does not accept included. A test asserts it appears in no error and
  no log line of the code under test.

Behaviours a test can rely on: a code works once, and a failed redemption
uses it up; a device poll sooner than the advertised interval (five seconds)
after the last poll is answered `slow_down` and raises the interval by five
seconds, unless the grant has been approved; client credentials are accepted in
an HTTP Basic header or in the form; the authorization endpoint serves no page.
`BeforeToken` runs before a token request is handled and may panic with
`http.ErrAbortHandler` to drop the connection. What net/http reports about the
server, such as the panic of a hook that panics with anything else, goes to the
test log until the provider is closed; a case that provokes such an error on
purpose says so.

## Trusting the provider

A test in the package that holds the code under test can hand
`CA.Pool()` to the outbound client through the package's own option. A test
that runs the whole program in one process reaches the provider through the
default client instead, and trusts it through `SSL_CERT_FILE`:

- **Set it in `TestMain`, before the process first reads the system roots**,
  that is before any TLS call and before `x509.SystemCertPool()`. Go reads
  the variable once. `t.Setenv` is too late, and so is setting it after
  another case has made a TLS connection.
- **On Debian-derived systems `SSL_CERT_FILE` adds the file to the system
  roots rather than replacing them.** No case may depend on the test authority
  being the only one trusted.
- Child processes the test starts inherit the variable.

```go
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "oauthtest")
	if err != nil {
		log.Fatal(err)
	}
	certFile, ca, err := oauthtest.WriteCA(dir)
	if err != nil {
		log.Fatal(err)
	}
	os.Setenv("SSL_CERT_FILE", certFile)
	caForTests = ca
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
```

## Boundaries

- **Only tests import it.** It sits under `credential/internal/`, so nothing
  outside `pkg/credential` can.
- **It imports only the standard library** and imports neither
  `pkg/credential/manager` nor any other credential package. What it serves
  is the protocol, never the module's behaviour.
- **Names are additive.** `credential.manager`'s own tests and the journey tests
  depend on the exported names, the `Entry` keys and the semantics of
  `RevokeGrant`. Add, do not change.
- **It serves no page and keeps no state beyond the process.**

## Running it

On this package alone:

```
go -C pkg test ./credential/internal/oauthtest/ -run '<TestName>'
env -C pkg golangci-lint run ./credential/internal/oauthtest/...
```

Run `golangci-lint` from inside `pkg`: handed an absolute path from outside the
module it prints zero issues without loading the packages.
