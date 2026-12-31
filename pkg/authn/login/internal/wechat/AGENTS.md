# pkg/authn/login/internal/wechat

The thin WeChat client the two WeChat login entries share. It is not a module
and registers nothing: it is the one place the token exchange, the error
sanitizing, the flow state and the subject rules live, so the website-application
entry (`authn/login/wechatweb`) and the official-account entry
(`authn/login/wechatmp`) each hold only their own credentials, scope and
authorization endpoint.

It binds no WeChat SDK. The libraries that cover WeChat are written for it as a
platform rather than for the one step this package needs, and between them they
depart from what that step requires: they ask for `client_id` and `client_secret`
where WeChat wants `appid` and `secret`; they read a failed exchange as a missing
access token and drop the `errcode`, so an expired code, a reused code and a
wrong application secret cannot be told apart; they lose `unionid`, so one person
gets two subjects across the two entries; and they carry the application secret
in a URL, which the boundary below forbids. Those reasons are specific to this
one provider and are not a precedent for another.

The API is the package's godoc.

## Boundaries

- **A URL carrying the secret never leaves this package.** WeChat's token
  exchange puts the application secret in the query string, so the request URL is
  a credential. Every error this package returns drops the URL before it is
  handed back, and the `*url.Error` net/http returns — whose text carries the
  whole URL — is unwrapped rather than passed on. A new outbound path holds the
  same invariant and its tests assert it for every failure it can produce.
- **The outbound client is the restricted one, wrapped for the trace and the
  record.** [New] builds it from `pkg/internal/egress`, which refuses a destination
  that is not a public https address; a test names its own client to reach a
  loopback server. The client the default path builds then wraps its transport
  in `observability.Transport` and, inside it, `log.Transport`, so an exchange
  carries the call's span across the hop and leaves one record, success or
  failure. The record names the method, host, path, status, outcome and
  duration and never the query, where the secret and the code travel; a
  transport failure is recorded through the cause under net/http's `*url.Error`,
  so the URL is dropped there too. A client a test injects is used as it stands
  and is not wrapped. `client_log_test.go` drives both outcomes through the
  default client and holds that neither the secret nor the code reaches the
  record.
- **A non-zero errcode is a refusal; anything else that is unreadable is an
  outage.** The token endpoint answers HTTP 200 with a non-zero `errcode` for a
  bad code or bad credentials, and that is a *RefusalError whose class the caller
  tells apart with `errors.Is`. A status other than 200, a body that is not a
  token response, a body that names no open id, and a transport failure are
  `ErrProviderFailed`, which the caller answers an outage rather than a refusal.
  Neither carries the provider's own words about anything the client sent.
- **The caller holds the state, this package only shapes it.** [State] draws a
  64-character value and keeps the digest as the private flow state; the value
  goes to the provider and comes back, and the callback compares it in constant
  time. This package has no store; the flow record is the login engine's.
- **The subject rules are here and nowhere else.** An identity with a union id is
  bound under it with the open-id key offered as an alias; one without is bound
  under the per-application open-id key. No email is synthesized, and the name is
  fixed, because this client calls no user-info endpoint.
- **It reads no configuration and holds no credential of its own.** The two
  entries build it from their own decoded configuration and register the secret
  as a literal redaction rule before any logger is bound.

## How to run it

From the module directory:

```
env -C pkg go build ./authn/login/internal/wechat/...
env -C pkg go test ./authn/login/internal/wechat/...
env -C pkg go test -race ./authn/login/internal/wechat/...
env -C pkg golangci-lint run ./authn/login/internal/wechat/...
```

Run `golangci-lint` from `pkg`, never from the workspace root with an absolute
path: run from outside the module it loads no package and still exits 0.

A case drives the client against a loopback TLS server — `httptest` started with
`StartTLS`, reached through `egress.New` with `AllowLoopback` and the server's own
certificate in `RootCAs` — and asserts the request shape, each failure the token
endpoint can produce, and that no failure carries the secret. A transport failure
is driven by injecting a client whose transport returns a `*url.Error`, so the
URL-stripping is asserted without a network.
