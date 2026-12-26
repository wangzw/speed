# pkg/authn/workload

The workload identity exchange: it registers RFC 8693 `token-exchange` at the
token endpoint, verifies an identity token from a configured issuer, hands the
verified facts to the host's `WorkloadResolver`, and creates a `workload`
session and one access token from the grant. It keeps no table and mounts no
route; the request arrives at `POST B/token`.

The API is the package's godoc.

## Boundaries

- **The token endpoint is `authn.token`'s.** This module registers a
  `grant.Handler` in `Init` and writes no response. The token module owns the
  form, the registration window (`Migrate` opens it, `Start` seals it), the
  OAuth error shape and the `token-exchange` metric operation. A handler error
  maps by sentinel: this package returns `grant.ErrInvalidRequest`,
  `authn.ErrTokenInvalid`, `authn.ErrWorkloadRejected`, `authn.ErrInvalidTarget`
  or `authn.ErrUnavailable`, and a plain error means a host defect.
- **The account is the host's decision; its tenant is the account's.**
  `WorkloadResolver` is the one seam that says which account a workload acts as
  and which facts are bound to the access, and it names no tenant. This module
  never infers an account from a claim; it reads the account and its owning
  tenant from `ServiceAccounts`, checks that the account is an enabled service
  account and binds the session and the access token to that tenant. A
  `WorkloadGrant` whose attributes fall outside `authn.workload.*`, or a
  `ServiceAccount` whose `Tenant` is not tenant-shaped, is a defect: a plain
  error, answered `temporarily_unavailable` and logged at Error, with no audit
  row. An absent account, an account that is not a service account and a
  disabled account are `ErrWorkloadRejected` with an `account` audit row.
- **No refresh token, no stored identity token.** Every exchange makes its own
  `workload` session and an access token; the session and the token take one
  period, read from `authn.token.access-ttl` by path. The identity token may be
  replayed until it expires; the module keeps no record of one it saw.
- **The session comes first.** `Sessions.Create` runs before `Tokens.Issue`, and
  a failed issue revokes the new session with `ReasonIssueFailed`. The two are
  not in one transaction.
- **Verification is go-oidc's.** Discovery and the remote key set go through the
  restricted egress client (`egress.New`, wrapped as `authn.sso.oidc` does),
  with the 5 s total period as `http.Client.Timeout`. `allow-loopback` and
  `root-ca-file` are the only configuration the client reads; `allow-loopback`
  writes one Warn when on. Discovery is fetched on first use, never at start.
  The key-set fetch is limited to one per issuer per minute; a refused refetch
  is `ErrTokenInvalid` when the last fetch succeeded and `ErrUnavailable` when it
  failed.
- **The audit is best effort.** One row `authn.workload.exchange` names the
  accepted service account as its object (empty when refused before the resolver
  answered) and carries `issuer` and `subject` once both verified. An unreachable
  issuer and a failed dependency write no row.
- **Empty means off, missing means fail.** An empty `authn.workload.issuers`
  states `StateDisabled` in `Prepare`, so the grant is never registered and the
  token endpoint answers `unsupported_grant_type`. A non-empty list makes
  `WorkloadResolver` and `ServiceAccounts` required, and an assembly without
  either fails before any instance is constructed with `core.ErrMissingProvider`.
- **The descriptor declares the audit vocabulary of the exchange rows this
  module writes.** Its `audit.Vocabulary` names `authn.workload.exchange`
  under `<action>.title`, and the outcomes `token`, `rejected` and `account`
  (kind `failure`) under `authn.workload.outcome.<outcome>`, which the
  module's catalog carries in zh-CN and en-US; `issuer` (kind `failure`) is
  declared under `authn.sso.outcome.issuer`, borrowed from `authn.sso`, which
  carries its title. Audit calls use `audit.OutcomeSuccess`.
