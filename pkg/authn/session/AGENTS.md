# pkg/authn/session

The session module: the login sessions of the identity system. A browser
session is a cookie, a token session stands behind an access token and a
refresh token, a service session is one row per service-account secret, and a
workload session is one row per token exchange. They share one table,
`authn_sessions`, and one revocation surface.

The module is the only place the session cookie is named, written, cleared
and read. It delivers the session store (`authn.Sessions`, exclusively), a
credential-verifying backend that recognises the session cookie
(`authn.Verifier`, non-exclusively) and the hook that cleans up after an
account is disabled or deleted (`authn.AccountLifecycle`, non-exclusively). One instance satisfies all
three, and it also implements the optional `authn.CookieClearer` that the
gateway discovers by a type assertion.

The API is the package's godoc.

## Boundaries

- **The session library, `scs`, is used for the token, its digest in the
  store, the cookie's attributes and the creation path, and for nothing
  else.** The store adapter over the table, the public identifier, the
  revocation, the period of each kind, the node-local caches and the token
  rotation are this package's own. The library appears in this package and
  in no signature of the interface package.
- **The store adapter caches nothing and never decides revocation.**
  `FindCtx` finds only a live browser row; `CommitCtx` creates a row and
  ignores the expiry the library computed; `DeleteCtx` unlinks a token and
  sets nothing else. Revocation is `Sessions.Revoke` and is the row's
  `revoked_at`.
- **A cached answer is bounded by `check-ttl` and is a relaxation, not a
  decision.** The three caches (session, account snapshot, impersonation
  record) are `internal/acctcache` instances built for one value of the
  setting; a change of the setting replaces the set. The `sid` index is the
  session module's own, beside those caches: `acctcache` holds one key per
  entry, so clearing a session-cache entry by a session's second key (`sid`)
  needs an index the module maintains itself, bounded to the same capacity and
  cleared and evicted with the caches. A value a request reads is shared and
  read-only; a reader that merges something into it copies first.
- **The correctness of validity does not depend on the cleanup hooks
  running.** Every verification checks the account's status and `valid_after`
  as well as the row, so a hook that was missed still does not let a session
  through. The hooks and the events only shorten how long a stale row lives.
- **No token, cookie value, password or secret reaches a log line, an error
  text, an event or a metric attribute.** A token is held as its digest from
  the moment it is read; a public session identifier is no credential.
- **Failures are fail-closed.** A value that cannot be a token is refused
  before any read; a database that cannot be reached is `Unavailable` and
  the cookie is left for the browser to send again; a cookie that does not
  hold is `Denied` and the gateway clears it. A cache entry the idle period
  ran out of, and an entry past `check-ttl`, are both re-read.
- **The table is this module's.** `migrations/{postgres,sqlite}` hold the
  migrations that create `authn_sessions` and widen its kind check; `Start`
  probes the table and
  fails with `ErrNotMigrated` when it is absent, because `New` does not touch
  it (on a first start it is not there until the migration runs). Rows carry
  no foreign key; every time in them is UTC, and a read normalises the zone.
- **The cookie's configuration is read from the gateway's address.** The
  cookie is built by `internal/cookiename.Cookie` from the public URL, the
  `Domain` and the `SameSite` (`cookieSpec.cookie`), so it is always
  `HttpOnly` with `Path=/`; its name is `internal/cookiename.Name` of the
  public URL: `__Host-authn-sid`, or `__Secure-authn-sid` with a `Domain` when
  `authn.session.cookie-domain` is set, and `authn-sid` when the public URL is
  http, which startup admits only on a loopback host, where WebKit refuses a
  prefixed cookie. It is `Secure` as `internal/cookiename.Secure` of the same
  URL says: on https, and not on http, where WebKit on Linux refuses a
  `Secure` cookie. The scheme of the public URL decides both, not its host.
  The manager's cookie takes every attribute from a cookie built that way, so
  `SetCookie` and `ClearCookie` carry them, and the clearing cookie a reply
  attaches is built that way with `Max-Age=0`; this module allocates no
  `http.Cookie` of its own. `authn.session.same-site` is `lax` or
  `strict`. A configuration that cannot run on (`same-site: none`, or an
  `authn.gate.mount.public-url` that is http on a host other than a loopback
  one) is `ErrInsecureConfig` from `Prepare`, and a `cookie-domain` on an http
  public URL is `ErrInvalidConfig`, since a cookie with a `Domain` needs the
  `__Secure-` prefix and so `Secure`, so a module a drive includes fails the
  startup rather than running insecurely.
- **The routes are mounted through `mount.Mounter` and the access level is
  registered beside them.** `GET /session` is optional and impersonable and
  answers `authenticated: false` with no credential; the other four are guarded
  and impersonable. The read and logout act on the operator's own session;
  listing and revoking sessions act on the effective account's sessions, so an
  impersonating identity neither lists nor revokes the operator's own.
- **The routes are declared as HTTP operations, and the fragment is generated
  from the declarations.** `operations.go` declares the five operations —
  method, path relative to the API root, summary, description, path parameter
  and responses — and binds each handler's input and answer types. The session
  read, the listing and the bulk revocation use `Operation[In, Out]`, so the
  entry point binds the request and writes the declared body; logout and
  revoking one session use `ReplyOperation[In]`, because they answer 204 and
  clear the session cookie through `WithCookies`. `openapi/session.json` is a
  build product of the same declarations, generated by `pkg/internal/openapigen`,
  never written by hand. The mounter takes each route's path from its
  declaration, so the fragment and the registration cannot drift.
- **A new kind of session, a new credential a backend stands for, or another
  reader of the table** belongs in this module only as a deliberate change,
  because the periods, the validity judgement and the revocation surface are
  settled here.
- **A workload row is outside the self-service surface.** It is not listed, it
  is not among the rows `RevocableSessions` and `RevokeAccount` end, and it
  takes no `max-per-account` slot; it ends at its absolute period alone, which
  `Create` holds to an hour, and the sweep deletes it by `expires_at`. Its
  payload carries `authn.workload.*` entries and no `idp.*`.
- **A bound tenant is a payload fact of a token, service or workload session,
  never of a browser session.** It is stored under `bound_tenant`; `Create`
  refuses with `ErrInvalidArgument` a browser session that names one, a
  workload session without one, and a value that is not tenant-shaped. A
  service session is created only by `ForCredential`, whose `boundTenant` is
  required, written into the payload and checked against an existing row: an
  empty value, or one different from the row's bound tenant, is
  `ErrInvalidArgument`; a live row already matching the expiry and tenant is
  only read and writes nothing. `Status` and `StatusFresh` fill
  `SessionStatus.BoundTenant` from it; an inactive status carries it empty; a
  stored browser row whose payload names one is corrupt and authenticates
  nobody; the listing and `SessionInfo` do not show it. Revoking a service
  secret revokes its session through `RevokeCredential`; the
  `AccountLifecycle` hooks carry no service-secret method.
- **An OAuth client is a payload fact of a token session.** It is stored
  under `oauth_client` as an identifier and the name the consent page showed;
  `Create` refuses with `ErrInvalidArgument` a non-zero client on a kind other
  than `token`, and one with an empty identifier. `Status` and `StatusFresh`
  fill `SessionStatus.OAuthClientID` from it; an inactive status carries it
  empty; `SessionInfo` carries the whole value; a stored row without the key
  decodes with a zero client.
- **The client is a fact of the session row.** `Create` stores
  `NewSession.Client` in `client_ip` and `user_agent`, cut to 64 and 200
  characters respectively. `Get` and `List` return it as `SessionInfo.Client`;
  the self-service listing returns it as `client_ip` and `user_agent`. It is
  for showing only, no ground for a judgement or a binding.
- **A setting moved toward more lenient is visible after the fact, never
  blocked.** The subscription to `settings.changed` writes a `Warn` and a
  best-effort `authn.settings.relaxed` audit row naming the key and the
  direction and no value; the settings it watches are `idle-timeout`,
  `absolute-timeout`, `token-absolute-timeout`, `sso-absolute-timeout` and
  `check-ttl`, each relaxing in the `increase` direction (`relax.go`,
  `TestARelaxingChangeWritesAWarnAndAnAuditRow`).
- **The descriptor declares the audit vocabulary of the rows this module writes.** Its `audit.Vocabulary` names `authn.logout` and `authn.session.revoke` under the title keys `<action>.title`, and the module's message catalog carries their titles in zh-CN and en-US. `authn.admin` declares `authn.session.revoke` under the same key without the text. `authn.settings.relaxed` and its outcome `relaxed` are declared by `authn.account`, not here.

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
go test -race ./authn/session/...
go test -tags=integration -race ./authn/session/...
```

The tests run over both dialects the store supports (SQLite and PostgreSQL)
and need the same fixtures the rest of the repository uses. Only the SQLite leg
belongs to a default run; the PostgreSQL leg needs the `integration` tag and the
repository's compose stack, and acquires a database through
`pkg/internal/pgpool/pgtest`, which fails rather than skips when nothing answers
there.

The fragment is regenerated after a change to the operation declarations:

```
UPDATE_FRAGMENTS=1 go -C pkg test ./authn/session -run TestTheFragmentIsGeneratedFromTheDeclarations
```

Without the variable the same test is the drift gate; `make check` runs it.
