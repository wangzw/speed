# starters/demo

A runnable, copyable skeleton of a speed product. Copy this directory, rename
it, and grow a business on it. It assembles this repository's modules into one
program — an HTTP entry point and its endpoints, the platform baseline below,
the logging and telemetry providers, the operations surface and the frontend
host — and writes the command tree that says what each run may be.

It is a starting point, not an evaluation host. The modules under `pkg/` deliver
the seams; this program shows one way to put them together. It ships no business
domain: `server/modules/` is the empty slot a product's own modules land in.
Because it seeds no business data, several surfaces open empty in the browser:
the object store, the admin dashboard beyond the tenant counts it reads from
the platform's own roster, and the notification inbox (the baseline dispatches
no periodic notice, so only an ownership transfer writes into it; the
end-to-end assembly turns the fixture's switch on, see "The end-to-end
assembly's notification fixture" below). The preference matrix does not open
empty: it lists every type the available modules declare, including the
fixture's `demo.notice` in a run that stands the fixture down. An empty
surface is the baseline doing what it says it does, not a capability left
unfinished — the data is the product's and its users' to produce.

It is two trees under one directory. `server/` is the Go program — its own
module, its configuration samples and the frontend bundle it embeds; `web/` is
the frontend package, whose source and build tooling live there and whose build
output lands in `server/dist/`. The build output sits inside the Go tree because
`go:embed` reaches only files under the embedding package's own directory and a
pattern may not climb out with `..`.

## The platform baseline

The program names the platform baseline: every platform capability that starts
without a credential, an external account or a service outside the deployment
stack. What that leaves out is the capability that needs one of those, and a
product adds it once it holds the dependency:

| Left out | Why |
|---|---|
| `authn.login.google`, `authn.login.github`, `authn.login.wechat-web`, `authn.login.wechat-mp` | a social provider's client credentials |
| `authn.sso.oidc`, `authn.sso.saml` | an enterprise provider's client credentials and metadata |
| `sms.*`, `authn.login.sms`, `authn.mfa.sms`, `authn.sms` | an SMS vendor's account |
| `mail.smtp` | an SMTP account |
| `authn.emailcode` | a mail carrier to send through; the end-to-end assembly pairs it with `mail.log` |
| `objectstore.s3` | an S3 account and bucket |

The test of a doubtful module is the module's own contract: if its required
configuration items cannot be given a value that starts, it does not belong
here.

**The baseline carries WebAuthn (`authn.mfa.webauthn`), and it is the one
capability the criterion admits that a copy still has to be given
deliberately.** Its relying party is bound to the origin the deployment is
reached at — an item `testdata/` carries, not a credential or a service — so it
starts with nothing external and passes the test above. It is named here so the
skeleton can show what the platform's management surface is for: a step-up asks
for a factor kind the session has not already proved, and with TOTP as the only
kind a session that signed in with TOTP has nothing left to raise itself with, so
the step-up start is refused. TOTP beside WebAuthn gives the step-up a factor
kind to offer, and WebAuthn is the one the bundled deployment carries.

The bundled frontend carries the passkey step to completion: `@speed/auth-ui`,
`@speed/account-ui` and `@speed/admin-ui` each drive the browser's WebAuthn
ceremony (`navigator.credentials.create`/`get`) from the step's own options and
report the credential it returns. Enrolling the passkey and completing the
step-up both work on the bundled UI (see "Re-authentication and impersonation on
a fresh copy" below).

**The baseline leaves out the static operator password table (`authn.static`),
though the criterion would admit it: it needs no external service, only the
table the configuration names.** It is the one backend that takes the Basic
scheme, and a browser opens its native password prompt for a Basic or Digest
challenge on any 401. This skeleton serves the frontend bundle to a browser, so
a 401 carrying Basic — a lapsed session or token on a guarded endpoint — would
put a native password box in front of a signed-in user instead of letting the
frontend end the session and return to its own login page. The session cookie
and the bearer token carry every caller the guards here reach, so the demo wires
no Basic backend and `testdata/` carries no password table; a copy that wants a
Basic-authenticated operator or probe adds `authn.static` and its
`authn.static.subjects` table back itself.

The roster is written in two places in the server package. `main.go` carries
`baselineServe` and `baselineWorker`, the platform core: the modules a run
always names because they start without a credential, an external account or a
service outside the deployment stack. `capabilities.go` carries
`capabilityModules`, the compile-time ceiling: every other capability the
program can run — the social login methods, the enterprise OIDC and SAML
methods, the SMS family, the mail carriers and the verification-code sender, the
MCP endpoint, the notification fixture, the context fixture, the workload token
exchange and the host's workload resolver — compiled into every build and named
by `serve`. A module in that list is considered, not started: each states in
`Prepare` whether its configuration lets it run, so one binary serves both a
bare run and a fully configured deployment. `authn.workload` states `StateDisabled` on an empty
`authn.workload.issuers`, which is what the baseline and the unmodified
end-to-end template give it, so the token endpoint answers
`unsupported_grant_type` for the exchange there. `demo.workload` delivers
`authn.WorkloadResolver` and has no switch: with the exchange standing down it
has no caller. `worker` names the background modules that need neither a
router nor a gateway — the roster, settings, the job queue and its scheduler, and
the outbox relay. The stack's engine, key-value backend, event backend and export
provider are named on the commands rather than on the stack node, so `migrate`
still runs the engine and the declarations alone.

### What a run names and what the imports reach

Naming a module in the command tree, importing its package, and its own
configuration answer three different questions:

- **The command tree decides what a process considers.** A module an `Include`
  list names takes its place in that run's participating set; a module nothing
  names is never assembled and never started.
- **The binary's imports decide what the contract document covers.** `gen` and
  `/openapi.json` merge the `http.Spec` fragments of every module the imports
  reach — the available set — whether or not a command names that module for a
  run.
- **A named module's own configuration decides whether it starts.** Every
  participating module states in `Prepare` whether it runs. An optional
  capability whose configuration is absent stands itself down with a reason in
  the startup diagnostics; a half-configured one fails the start naming the
  item.

So every platform module that declares an HTTP fragment is imported. `sms.admin`
is in `capabilityModules` and named by `serve`; it runs only when its
configuration enables the SMS family, which the end-to-end configuration does and
the baseline does not. `authn.sso.saml` is in `capabilityModules` too and named
by `serve` in every build; it runs only when `authn.sso.saml.enabled` is true,
which the end-to-end configuration sets and the baseline leaves off. Both fragments
still describe the platform's API surface.
Leaving one unimported would drop its operations from the merged document with
no error — the document would simply be smaller than the platform contract. The
SAML method is imported through `server/capabilities.go`, and `server/main.go`
keeps the blank import for `sms.admin` beside a comment saying why; the
declarations of a module reached either way are collected by the stack node's
`IncludeAllDeclarations`, and no baseline `Include` names it.
`authn.serviceaccount` is imported as a named package in `server/main.go` and
named by `baselineServe`, so every baseline run mounts its platform and tenant
management routes and reports the static feature `authn.serviceaccount`. The
tenant group's nine routes are registered as open in `management.access`, so
the path-tenant check and the authorization guard apply to them like the other
tenant-management routes.

### The end-to-end assembly

The end-to-end assembly is the configuration the end-to-end tier runs the
skeleton with, not another build. Its global setup (`web/e2e/global-setup.ts`)
builds one server binary tagged `e2e`; the tag swaps only the embedded frontend
bundle from `dist/` to a `dist-e2e/` the setup builds first, and leaves the
capability roster and the naming lists alone. The same binary runs over two
templates: the end-to-end configuration template `server/e2e/config.yaml` holds
the configuration this section describes, and the deploy fixture renders the Fly
deployment's configuration from `deploy/fly.yaml.tmpl`. Every capability the
program can run — the four social methods, the enterprise OIDC method
(`authn.sso.oidc`), the enterprise SAML method (`authn.sso.saml`), the SMS
family with the `sms.log` log carrier and the `sms.admin` template page,
name-and-password registration with `authn.emailcode` over the `mail.log` log
carrier, and the SMS second factor (`authn.mfa.sms`) — is compiled into every
build and considered by `serve` (`capabilities.go`); whether one starts is its
own configuration decision.

**The end-to-end assembly runs the enterprise SAML method.** `authn.sso.saml` is
in `capabilityModules` and named by every build's `serve`; the end-to-end
configuration turns its switch on with `authn.sso.saml.enabled: true`, which a
baseline or deployment leaves off. A SAML provider is data in the `authn.sso`
register, so the assembly lists a `saml` enterprise method and the end-to-end
tier can drive an SP-initiated sign-in against its local identity provider
(`web/e2e/fixtures/saml-identity-provider.ts`). That provider's responses are
signed by `server/e2e/samlsign`, a command the end-to-end global setup builds
into its own run directory; nothing in the program imports it. It signs with
goxmldsig, the library the method validates with, and carries its own test
(`TestTheSignedResponseValidatesAgainstTheCertificate`).
`TestE2ERunServesTheSAMLLoginMethod` holds that the configuration reaches the
assembly.

`mail.log` is a carrier built through `mail.NewModule`, the same factory
`mail.smtp` uses: it reaches no relay and writes each rendered message to the
process log. `authn.emailcode` renders `authn.email.verify` in the language the
request announced (falling back to English) and hands the message over. Register
the code for the walkthrough with `verification_code`; the value is not logged
under `code`, because that name is a registered sensitive key of the process and
the logging layer would mask it.

**The end-to-end assembly runs the anonymous password reset on both channels.**
The end-to-end configuration sets the `authn.login.password-reset` setting to
`open`, and
`sms.registry.templates` declares the optional `authn.code.reset` template
beside the three required ones — declaring it is what makes the SMS module
publish the reset purpose and the carrier able to carry it. `authn.emailcode`
provides `authn.EmailResetCodeSender` from its compiled-in catalog, so the mail
carrier serves the email channel. The sign-in surface therefore carries the
forgot-password entry, `/password-reset` is the host's own page over
`@speed/auth-ui`'s `PasswordResetScreen`, and the reset code arrives through
`mail.log` or `sms.log` like any other verification code.

The inbox and number resend windows are held by the destination across purposes,
so a reset sent shortly after the account proved that same address or number is
suppressed: the surface still shows its sent notice, and its resend control —
which states the remaining interval — is what releases the message. The two
journeys read that control rather than sleeping.

`server/e2e/config.yaml` is the configuration the assembly reads. It keeps
`authn.account.signup` and `authn.account.password-signup` open, widens the four
`authn.login.email-*` budgets and lowers the resend interval to its floor so a
person can walk the flow, points the database, key and object root under
`var/`, names the endpoints `sms.admin` mounts on, states the log SMS carrier's
per-template verdicts in `sms.log.approvals` (en-US approved, zh-CN pending),
opens the notification fixture with `demo.notification.enabled: true`, opens the
context fixture with `demo.context.enabled: true`, writes the workload outbound
section (`authn.workload.allow-loopback` false, `authn.workload.root-ca-file`
empty, the issuer list and the binding list empty), and
lowers `sms.registry.poll-interval` to 200ms so the registry reads those
verdicts on the next list read. Baseline `serve` names the same capability
roster but its configuration leaves the carriers unconfigured and registration
closed, so those capabilities stand themselves down and the baseline login page
advertises no registration entry.

The same file carries the `authn.sso` block the enterprise OIDC method reads.
It states the deployment defaults — `allow-private-egress: false` and both
outbound seams empty — so the TXT lookup of a domain-ownership proof takes the
system resolver and the method's egress trusts the system roots. A walkthrough
that drives the enterprise journey points the three at local fixtures the end-to-end
harness starts: the resolver address of a UDP stub that answers the test
domain's TXT name, the CA file that signed the local provider's certificate, and
the loopback relaxation its egress client needs. Those are fixtures, not
deployment values; a deployment leaves the block as it stands. The two items
that are not seams are `authn.sso.oidc.enabled: true` and
`authn.sso.saml.enabled: true`, which turn the methods on: each is compiled into
every build and stands itself down when its switch is absent, so a baseline or a
deployment offers no enterprise entry and the end-to-end assembly offers both.

The walkthrough is: register a username, email and password; sign in with the
password through the ordinary flow; add the email under the account's own
identifiers; read the code from the `log mail:` line; submit it to
`POST /api/v1/auth/identifiers/verify`; watch `/api/v1/auth/me` report
`verification.state = verified`; then read the account's own tenant list,
which names the tenant the account's transaction wrote. Registration
itself sends no mail, and `sms.log` verifies a phone the same way without
lifting the registration limit.

#### The end-to-end assembly's notification fixture

`server/notification_fixture.go` is compiled into every build and named in
`capabilityModules`, and gives the member-notification and SMS-template journeys
a running counterpart. It supplies what the baseline deliberately lacks.
Whether a run dispatches it is the fixture's own `Prepare` decision, stated by
the explicit switch `demo.notification.enabled`: there is no state to infer it
from, because the type is present in every build and the tenancy roster is data.
With the switch absent or false the fixture states `StateDisabled` and takes no
part; with it true the worker and its schedule run. The preference recipient is
not the fixture's to name: the host names it in every assembly (see the
notification surface entry under "The defaults document and the override
documents"). There is no half-configured state: the switch is the whole of the
fixture's own configuration.

- **A type.** It declares `demo.notice` — group `demo`, default channels
  `in_app`, `email` and `sms`, unsubscribable — with its text in
  `server/demo_notification_locales/en-US.json` and `zh-CN.json`. The
  catalog's `demo.notice.sms.template` entry names the runtime SMS template
  the template-rollout journey registers (`demo-notice`), and the type's
  parameter whitelist admits `to`, which is both the dispatch's destination and
  the template's only declared parameter. The declaration lives on the module
  rather than on the enabled run on purpose: `notification.preferences` and
  `notification.delivery` collect the type taxonomy with `core.Resources` over
  the *available* set, not the running set, so the type is part of the
  compile-time ceiling even in a run that stands the fixture down. Disabling the
  fixture leaves the type in the taxonomy and removes the worker and the
  schedule from the feature set; a member can still turn the type's channels
  off, because the recipient the preference write needs is the host's.
  `server/e2e_notification_isolation_test.go` holds that boundary in the
  default build.

- **A recipient-aware dispatch.** The fixture resolves each recipient's proved
  phone and email address. A proved phone is the single destination and the sms
  channel; with no proved phone the dispatch falls back to the email address and
  the in-app/email channels. Because the capability carries one destination
  parameter for every external channel, the fixture prunes the channel the
  destination cannot address through the preference seam before it submits —
  monotonically, so a channel the recipient turned off is never re-enabled. An
  account with neither a proved phone nor an address is skipped rather than
  failed.

- **A worker-driven dispatch.** The module declares a `jobs.Schedule`, and the
  platform's scheduler enqueues one job per tenant per window. The module's
  handler turns each job into one dispatch per addressable active member. Each
  dispatch renders in the recipient's own language — the account's stored
  `i18n.locale` preference when it has one, and the platform's default locale
  when it does not — so one window addresses a member who chose Chinese in
  Chinese and a member with no preference in the default. The dispatch is the
  real one — `notification.Dispatcher` validates it against the collected
  taxonomy, the job queue carries it, and the delivery pipeline writes the
  in-app row and renders the external channel through `mail.log` or the
  log SMS carrier. `server/e2e/config.yaml` lowers
  `jobs.scheduler.tick` to two seconds, so a tenant created during a walkthrough
  starts receiving notices promptly; the dispatch window itself is the fixture's
  own constant. The worker's window is the member-notification journey's
  dispatch, not the SMS-template rollout journey's proof.

`TestE2ENotificationJourneyIsReachable` is the worked check: a registered
member gets a tenant, the worker writes the type into the inbox and the email
renders from the catalog, the member turns the email channel off and the write
succeeds, an anonymous caller is still refused, and the following windows send
no email.

#### The end-to-end assembly's MCP endpoint and context fixture

The `mcp` module is named in `capabilityModules`, so every build can serve an
MCP endpoint, and it states in `Prepare` whether it runs: `mcp.servers` is
empty in a baseline or deployment, and the module stands itself down with a
reason. The platform defaults declare the `mcp` endpoint on the `backend`
listener claiming `/mcp` and put it in `authn.gate.endpoints` and
`ratelimit.endpoints`; the Fly template declares the endpoint and claim and
inherits those two lists from the defaults. A request without
an identity therefore gets the gateway's 401, and one tool call is counted once
on `mcp` rather than again on the endpoint it replays into. The endpoint is not
in `tenant.resolve`, `tenant.admission`, `authz.guard` or `audit.journal`:
those layers run on the replay's target endpoint, and the audit row belongs to
that call.

`server/context_fixture.go` is the tool the assembly serves. It declares
`demo.context.get` (`GET /api/v1/tenants/{tenant}/demo/context`) on the `api`
endpoint in the `tenants` scope, requiring the tenant-governed permission
`demo.context.read` and writing an audit row with that action on each successful
call. The module declares that action in its audit vocabulary, titled in
`server/demo_context_locales/`. Its reply names the resolved tenant, the acting
account and the identity's
`authn.workload.*` attributes. The operation exports itself to the MCP server
`agent` through `http.ExportTool`, read-only, and the module runs only while
`demo.context.enabled` is true: the baseline and the Fly deployment leave it
off, and the end-to-end configuration turns it on beside the server `agent` on
`/mcp/agent`. Its fragment stays in the merged document when the module stands
down, as a management surface's does.

The server `agent` also offers the MCP event `notification.inbox.message_created`,
which `pkg/notification/inbox` declares; the host adds nothing for it. An agent
subscribes with `events/stream` and receives the caller's new in-app messages in
the organization its token is bound to. `server/e2e_mcp_events_test.go` drives it
over plain HTTP, without an MCP client library. Its arrival case waits for a
window of the notification fixture. The cases that write messages turn the
fixture off and write rows with past write times into the case's own database, so
they wait neither for a window nor for the 2 seconds a message has to be old. The
case on access leaves the fixture on and writes no row.

#### The end-to-end assembly's impersonation fixture

The impersonation journey needs a state a hand walkthrough can only reach by
waiting past `authn.mfa.sensitive-min-age`: an operator that is not a member of
the target tenant, holds two two-step methods with at least one seasoned non-SMS
method, and can raise a stale session with a kind it did not prove at sign-in.
`server/e2e/factorseed` writes the seasoned factor for the named account; the
rest of the state is the assembly's own configuration and the product's own
flows, and a baseline binary reads none of it.

- **The factors, written outside the program.** `factorseed` writes an aged TOTP
  factor and, when asked, an SMS factor for the operator through the product's
  own registers. The TOTP seed is sealed by the database module through the TOTP
  module's encrypted seed register (`serializer:encrypted`), exactly as a browser
  enrollment would; the SMS factor keeps no data of its own. `factorseed` sets
  the TOTP row's `activated_at` — and
  `created_at` — two hours in the past, far enough past
  `authn.mfa.sensitive-min-age` (one hour here) that the impersonation gate reads
  the factor as seasoned; everything else about the rows is the register's own
  insert. The end-to-end harness also runs `factorseed` for the default `acme`
  member when a spec opts in with `seedMemberTOTP`, writing an aged TOTP factor
  for the service-account escalation path. The command is built by the
  end-to-end global setup into its own run directory and is not imported by the
  program; `seed` writes no factor.

- **The output streams.** `factorseed` writes only its JSON line to standard
  output; its log records, the platform modules' records included, go through
  the platform log module to standard error. Its narrow assembly registers
  config, the YAML format, the file source, `log`, `db.sqlite`, `authn.account`
  and `provisioningtest`, and before driving registers every module of the
  demo's assembly that declares migrations, as a registration only; it does not
  read the given configuration's `log` section, and always writes text at info
  level to standard error. The command declares the demo's migrations, so
  `db.sqlite` reports a migration as `unknown migrations` only when the demo
  does not declare it, and that report lands on standard error. The harness
  parses standard output as exactly one JSON line and prints a successful run's
  standard error into the run's output, prefixed with the command's name and
  what it was seeding.

- **The proven contacts.** The operator's email and phone are proved through the
  product's own verification flows: the walkthrough reads the codes from the
  `mail.log` and `sms.log` logs and submits them, adding the phone under the
  account's own identifiers through the account module. Both codes have a live
  path in this assembly. `factorseed` runs before `serve` and needs neither
  contact: the SMS factor keeps no destination of its own, and the step-up
  sends to whichever phone the account has proved when the challenge runs.

- **The assembly's additions.** `authn.mfa.sms` is in `capabilityModules` and
  named by `serve`; the end-to-end configuration gives it a live carrier, so a
  session signed in with TOTP has a disjoint kind to step up with, and
  `server/e2e/config.yaml` lowers `authn.impersonation.max-auth-age` to its
  one-minute floor (the declared default is five minutes; the domain is one
  minute to thirty) and seeds the target member of `acme` through
  `seed.members`. The target is the username `member` with no email address, so
  the notification fixture's mailbox counts stay what they assert. The operator
  is deliberately not a member of `acme` and holds no binding in that domain:
  `acme`'s tenant list names `member` as its administrator, so the operator has
  neither a membership nor a tenant-admin binding there. It holds
  `platform-admin` in the system (platform) domain alone. The impersonation gate
  does not read the sender's permissions in the target tenant, so the journey is
  still reachable.

After `seed`, run `factorseed` against the same configuration with the TOTP seed
(`JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP`, issuer `Speed Demo`, SHA-1, six digits, a
thirty-second period; import it into an authenticator, or run the
standard-library one-liner under "Exercising a write path"), a two-hour age, and
an SMS age. The seed is a fixture and not a credential. Then run `serve` and
sign in as `operator` (the username the seed writes; the proved address is not
selected as a login way) with `operator-dev-secret`. Prove the operator's email
and add and prove a phone from the `log mail:` and `log sms:` lines; the SMS
factor already exists and sends to that proved phone. Sign out and sign in again
with the password and the current TOTP code, wait out the one-minute freshness
window, open the admin's impersonation
page, pick the `acme` tenant and the `member` target, and submit. The start is
refused for freshness and opens the step-up; complete it with the SMS code from
the `log sms:` log line, and the start is replayed. The step-up offers SMS
because the session already proved TOTP; that is the branch this fixture exists
to make reachable.

`e2e_impersonation_isolation_test.go` holds the ceiling and the declared
default: the SMS second factor is in the capability ceiling every run compiles
in, while `authn.impersonation.max-auth-age` still declares five minutes when no
configuration narrows it.

#### The end-to-end assembly's workload issuer

`server/e2e_workload_issuer_test.go` gives the workload server cases an issuer
outside the process: per case, a fresh root certificate written under the
case's temporary directory, an HTTPS server on `127.0.0.1:0` whose certificate
that root signs, a discovery document and a key set, and the keys to sign RS256
and ES256 identity tokens. It is a test fixture, not part of the assembly:
nothing in the program imports it and it adds no dependency to the module.

A workload case copies `e2e/config.yaml`, replaces the `authn.workload` block
with `allow-loopback: true`, the written root certificate and one declared
issuer with its audience, and replaces `demo.workload.bindings` with the
mapping its token needs. The unmodified template keeps the issuer list and the
binding list empty, so the exchange stands itself down there; only a case turns
it on. The first case creates the bound service account through the platform
group of `authn.serviceaccount`, the second through the tenant group in its
owning tenant; a binding's `account` names the account identifier, so the case
starts the process once with empty bindings, creates the account, stops it,
writes the binding with the returned identifier and starts it again over the
same database. The binding has no tenant field: it names the account only, and
`authn.workload` checks that the account is an enabled service account and
takes its owning tenant. The resolver module requires neither `Accounts` nor
`TenantDirectory`, and a binding's `account` is checked at startup to be shaped
as an account identifier. The second case binds `tenant-admin` in the owning
tenant only, because a service account has one membership. Each case has its
own root, keys, database and ports; no case shares an issuer with another.

`server/e2e_workload_test.go` carries the cases: the declared issuer exchanges
while an undeclared issuer, a disjoint audience, an expired token and a key
outside the key set are refused; a run without issuers answers
`unsupported_grant_type`; and the exchanged token names the host's service
account, carries the bound facts, reads the bound tenant even where
multi-factor is required, is refused in another tenant, and leaves the host's
rejections as audit rows.

### The token signing key

`authn.token.signing-key-file` names `var/token-signing-key.pem`, a path relative
to the working directory. The program generates an ES256 key there on its first
run and keeps it afterwards: a key regenerated on every start would invalidate
every token already issued. The path is under `server/var/`, which `.gitignore`
keeps out of the tree, so a generated key is never committed. A deployment replaces the file
with its own key material — the token package's `GenerateKey("ES256")` mints one
to start from, and the token module itself neither generates nor rotates a key.

### The seed guard

`server/seed_guard.go` carries a module both the `serve` and `seed` rosters
name. Its `Prepare` refuses the run when the effective seed accounts come from
the defaults document while any configured listener is not loopback: the
compiled seed is the development operator the walkthrough publishes, and a
deployment that listens off the machine must not write it or serve it. Where the
account list came from is `config.EffectiveLayer` over `seed.accounts`, so the
check reads the layer and never the credential; when that query cannot answer
about the reader, it compares the effective account list with the compiled one.
The listener question is the classification in `server/listener_address.go`.
The refusal
names the seed, the listener and the two ways out: override the seed, or listen
on a loopback address. `server/testdata/` and the end-to-end configuration are
override documents with loopback listeners, and the Fly template replaces
`seed.accounts` and `seed.tenants`, so every shipped configuration carries on.

### Replace before serving real traffic

`server/defaults.go` holds the platform topology and nothing else: it carries
no credential and no value that differs between deployments, so a copy deploys
it unchanged. It is written in Go and encoded to JSON in its `Data` method, so
the document has no separate file to drift from and costs the host no parsing
dependency. The configuration files under `server/testdata/` are override
documents over it, and they ship the development values a copy replaces so it
starts as it stands. Every one of them is marked `DEV` in the file it appears
in; replace them all before a deployment serves real traffic. A sample's value
is that sample's own and does not stand for a product default: the defaults,
the site name in the authenticator and passkey prompts included, live in
`server/defaults.go` and the deployment template, and the samples keep whatever
value they were written with:

- **The initial operators** (`seed.accounts`) are the accounts the `seed`
  command writes. Replace every one of them before a deployment serves real
  traffic. The sample configurations give each a plaintext password, which is
  the one development value here written in the clear; a deployment that will
  not carry that gives a `password-hash` instead — a PHC entry, the form
  `pkg/authn/static`'s `Hash` helper writes. A seeded account signs in through
  the login flow (`authn.login.password`) and the session cookie it hands out,
  not through an Authorization scheme. An identifier without an `@` is a
  username, which needs no proof; the baseline `testdata/` files name one,
  because an email address the host writes is an administrator's assertion
  rather than the holder's proof, and the baseline ships no mail channel. A
  stack that can deliver a code (the end-to-end assembly, the Fly image) may name an
  email address instead, and such an entry names a `username` beside it: every
  account is created with a username, and the username is the name the password
  login accepts. The address is written unproved, so it is neither a login way
  nor a default contact until its holder proves it and selects it on the
  account page.

  **The end-to-end assembly proves its operator's address through the product's
  own flow; the Fly image's operator starts unverified.** The end-to-end
  configuration (`server/e2e/config.yaml`) names an email address for the
  operator, and the walkthrough proves it from the `mail.log` code (see "The
  end-to-end assembly's impersonation fixture"), so management writes answer from
  the first sign-in. The Fly image's rendered configuration (`deploy/fly.yaml.tmpl` fills
  `seed.accounts` from `DEMO_OPERATOR_EMAIL`) asserts an address rather than
  proving it: the account reads `verification.state = pending` and every
  management human write answers 403 `contact-required` until its holder proves
  it. The first sign-in after a deployment upgrade therefore has to prove the
  address: open the account page's verification section, send a code to the
  operator's address, read it from the mailbox the Fly image's SMTP relay
  delivers to, and submit it. Management actions are allowed from then on. This
  is the expected state of an administrator-provisioned email, not a fault: the
  rule treats a provisioned address, an imported one and a self-registered one
  alike. A deployment therefore has to point `DEMO_OPERATOR_EMAIL` at an address
  that can receive mail, since no other path proves it, and set
  `DEMO_OPERATOR_USERNAME` to the name the operator signs in with. Proving the
  address does not make it a login way: the operator signs in with its username
  in every assembly, and the end-to-end assembly's proved address is likewise
  not a login way until its holder selects it.
- **The database encryption key** (`db.<engine>.encryption-key`) seals the
  columns a module encrypts at rest. Replace the `dev-only-change-me-…` value.
- **The lowered factor age** (`seed.settings`:
  `authn.mfa.sensitive-min-age: 1h`) exists only so the impersonation path can be
  exercised on a local copy; the declared default is 24h and this is the
  setting's lower bound. A deployment removes that seed entry or restores the
  declared default before serving real traffic.

## Layout

| Path | What it is |
|---|---|
| `Makefile` | The product's own build entry point: `make help` lists it, `make check` runs it. What a copy uses; inside the repository the root Makefile is the entry point |
| `server/main.go` | The command tree, the deployment-stack table, the baseline inclusion lists, the `gen` command, the placeholder command group, and `run()` |
| `server/host.go` | The environment prefix, the host's own module (the `config.HostIdentity` and defaults-document resources), and the endpoint constants |
| `server/capabilities.go` | The compile-time capability ceiling: every other capability compiled into every build and named by `serve` |
| `server/defaults.go` | The platform defaults document, written in Go and encoded to JSON, layered below every configuration file |
| `server/defaults_seed.go` | The seed section of that document |
| `server/seed_guard.go` | The startup guard that refuses the compiled demonstration seed on a non-loopback listener |
| `server/listener_address.go` | The loopback classification the seed guard uses |
| `server/signingkey.go` | The token signing key's path, and the first-run generation that puts a key there |
| `server/modules/` | The slot for this product's business modules |
| `server/treecheck/` | The checks that read files outside the module root: the committed contract artifacts, the frontend's prefix manifest, the deployment template and the entrypoint. The root Makefile's unit test legs always run this package; `make -C starters/demo test` caches it; the main package stays cacheable |
| `server/internal/demotest/` | What the main package's cases and `treecheck` share: the child-process environment, the prefix ownership table, and building the demo program |
| `server/internal/demomigrations/` | What the narrow assemblies register to declare the demo's migrations: `Declare` registers every module of the demo's assembly that declares migrations, as a registration only |
| `server/testdata/` | One override document per deployment stack: the deltas from `server/defaults.go` |
| `server/dist/` | The frontend build output, embedded by the Go program |
| `server/dist-e2e/` | The end-to-end tier's own bundle, produced by `web/e2e/global-setup.ts` and embedded only by an e2e-tagged build |
| `web/` | The frontend application's source and build; it writes into `server/dist` |
| `compose.yaml` | The four external backends the non-memory stacks run on |
| `Dockerfile` | The container image: the frontend workspace built first, then the Go program that embeds it. Built from the repository root, not this directory |
| `fly.toml` | The Fly.io deployment: one Machine, the volume, the two checks |
| `deploy/` | The container entrypoint and the configuration template it renders at start |
| `.gitignore` | Keeps the runtime state (`server/var/`) and the build output (`server/dist/`, and the e2e tier's `server/dist-e2e/`) out of the tree |

## Running it

The binary is one program on six stacks. The stack is a level of the command
tree, and everything below a stack runs on it, so every command is written
`demo <stack> <command>`.

A run has to be pointed at a configuration. The locator is a URI, and its scheme
selects the transport, so a local file is written `file:///path/to/config.yaml`
— the scheme is not optional. It is given on the command line with `--config`,
after the command or before it, or through the environment variable
`DEMO_CONFIG`.

Some of the configuration's values are paths relative to the working directory —
the token signing key, the object store's root, the sqlite stack's database — so
run the program from its module directory, `starters/demo/server`. The `sqlite`
stack needs nothing installed and keeps what it is given, so it is the one to
start with: seed the operator it ships with, then serve.

```
# from the repository root; -C runs the program with its module directory as the working directory
go -C starters/demo/server run . --config file:testdata/sqlite.yaml sqlite seed
go -C starters/demo/server run . --config file:testdata/sqlite.yaml sqlite serve
```

Or build once and run the binary from inside `starters/demo/server`, so the same
relative paths resolve:

```
go -C starters/demo/server build -o ./demo .
# then, with starters/demo/server as the working directory:
./demo --config file:testdata/sqlite.yaml sqlite seed
./demo --config file:testdata/sqlite.yaml sqlite serve
```

`migrate` runs the stack's database engine alone and applies every module's
declarations; `serve` runs the whole lifecycle and accepts traffic. The program
writes a `ready` record on standard output once every module has started and a
`stopped` record as it leaves, so a supervisor (or a test) that needs to know the
process is up waits for the record and not for a listening socket. Stop a run
with SIGINT or SIGTERM; it drains in-flight requests first. A second signal that
arrives while it drains ends the process at once, as the operating system's
default handling does; the host gets this from `pkg/hostrun`.

`seed` writes the initial operators `seed.accounts` names, always registers the
system tenant, registers the business tenants `seed.tenants` names with their
administrators, writes the memberships `seed.members` names, and writes the
runtime settings `seed.settings` names. At least one account must carry
`platform-admin: true`: the command refuses the account list otherwise and
names `seed.accounts`, because a admin with no platform administrator has no
path back. An account marked `platform-admin` becomes a member of the system
tenant and holds `platform-admin` in the platform domain (the system tenant's
domain) plus `tenant-admin` in the system domain; a business tenant never holds
`platform-admin`, which exists only in the platform domain. A tenant entry gives
`name` and `admins`, and may also give `settings`; every named administrator
gets a membership and the tenant-admin role in that tenant's domain, and the
first entry is written first.
The system tenant must not be listed under `seed.tenants`: the command
registers it itself and refuses an entry naming it.
It registers the system tenant with the display name `seed.system-display-name`
names, `Platform` in the compiled defaults, and fills that name into a system
tenant whose display name is empty; a display name an operator has set is left
alone. A `personal-` prefixed name is refused too: the list names the
deployment's business tenants, and personal tenants are built from account
creation. A member entry names a
tenant under `seed.tenants` and an account under `seed.accounts`; it is an
active membership unless it carries `suspended: true`. The two membership rules
differ: a `seed.members` row is written only while the run creates its account,
so an operator's add, suspend, resume or remove survives a later run; an
administrator named under a tenant entry (and a platform administrator's system
membership) is reconciled on every run — a missing membership is written and a
missing tenant-admin binding is added — because the configuration names that
account an administrator and the binding has no effect without the membership.
A setting under `seed.settings` is written into the global layer, and one under
a tenant entry into that tenant's layer, only while that layer holds no explicit
row for its key, so a value an operator changed through the settings surface
survives a later seed run. It carries the migrations with it, so it is
the whole of what a fresh copy does to a database before serving from it; a run
with nothing to reconcile writes nothing and says so. A permission a module declares
after an earlier run is added on the next run through the host's seeding
surface, so each administration role keeps everything the process declares while
the management surface stays unable to change it. The command names the personal
tenant module too, so its provisioning seam writes every seeded account's
personal tenant inside the account's own transaction. There is no switch: the
module is always in force when assembled, and an account without its space is
not a state the command can produce. The account creation hook then converges
what the seam wrote. The run has no HTTP
entry point: the audit journal skips its request-level layer, while the
account lifecycle hooks and the statement-level audit rows keep working.
Converging a builtin tenant-admin role first writes a mandatory
`seed.authz.tenant-admin.reconcile` row; the `seed` module declares that action
in its audit vocabulary, titled in `server/seed_locales/`. Routes belong to the
serve command. The tenant-admin role the seed writes in a
business tenant is builtin; the personal tenant's tenant-admin is not, because
the host adds its grants with the seeding surface and revokes the ones outside
the allowlist with the manager.

`seed` writes no second factor. The public `pkg/authn`
surface hands a host a registration step it does not let that host read, so a
seed cannot finish an enrollment; the admin's step-up gate therefore refuses
every write until an operator adds a factor in account settings and signs in
again, completing that factor at login, and `seed` says so on its way out. The
alternative — writing the factor's sealed row directly — would bind this
skeleton to the factor module's internals. The end-to-end assembly writes a
factor from outside the program instead (`server/e2e/factorseed`, see "The
end-to-end assembly's impersonation fixture"), through the modules' own
registers.

### Exercising a write path

Register the factor through the UI first: sign in, open the account page, start
two-step-verification enrolment, and confirm it with a code. Then sign out and
sign in again, completing the second factor at login. Only that second session
admits a write: enrolment does not raise the assurance of the session it
happened under, so a write attempted right after enrolling is still refused —
in a session that is no longer fresh, even the enrolment itself is refused by
the step-up gate. The factor is proven at the next login, and that login's
local multi-factor is what the write path accepts. A step-up cannot substitute
for that second login: it accepts only a factor enabled before the session's
authentication time, so the factor just enrolled under the current session is
not offered to it. The design settles the order the same way: a second factor
is satisfied at login.

The wizard renders the `otpauth://` URI as text; take its `secret` parameter
and compute the current code with a standard-library one-liner:

```
python3 -c "import base64,hmac,hashlib,struct,time; s=base64.b32decode('SECRET'); c=int(time.time())//30; h=hmac.new(s,struct.pack('>Q',c),hashlib.sha1).digest(); o=h[-1]&15; print(str((struct.unpack('>I',h[o:o+4])[0]&0x7fffffff)%1000000).zfill(6))"
```

The parameters are the design's: SHA-1, six digits, thirty-second period.

Two timing notes. A code cannot be replayed inside its window — the counter
must advance — so wait for the next window before a second sign-in that
completes the factor. And once a sign-in completes the second factor, the
session counts as freshly elevated for the configured recent window (ten
minutes by default), so a batch of writes can be exercised on one sign-in.

Impersonation needs more than the factor. Start with two accounts, write the
target into the tenant on the invitations-and-members page, and wait until the
factor has been active for `authn.mfa.sensitive-min-age` (one hour here, twenty
four by default) — a step-up cannot shorten that, because it is the factor's
age rather than the session's assurance that is refused.

Seeding is a step of its own rather than something `serve` does on its way up,
because a deployment nobody may administer until somebody says so is the posture
this skeleton ships. `serve` requires the system tenant the seed registers, so
the seed must run first on every stack. On `sqlite-memory` the step reaches a
later serve only if both commands point at the same database file: that stack's
`:memory:` locator belongs to the process that opens it, and seed and serve are
two processes. The suite therefore gives the stack a file locator; the stack to
sign in on is `sqlite`.

`version` answers with the program's version and assembles nothing:

```
go -C starters/demo/server run . version
```

`gen` writes the merged API document. Like every command under a stack it reads
that stack's configuration, so it is pointed at one too; it binds no port and
constructs no module, so the configuration it reads is never connected to:

```
go -C starters/demo/server run . --config file:testdata/sqlite-memory.yaml \
    sqlite-memory gen --title demo-api --version 1.2.3 -o /tmp/openapi.json \
    --features /tmp/features.json
```

The `serve` command's configuration is the sample under `server/testdata/`. The
four `postgres` stacks differ from the two `sqlite` ones in the backend section
alone, and `compose.yaml` brings those backends up:

```
docker compose -f starters/demo/compose.yaml up -d
go -C starters/demo/server run . --config file:testdata/postgres.yaml postgres migrate
go -C starters/demo/server run . --config file:testdata/postgres.yaml postgres serve
```

### Deploying to Fly.io

`Dockerfile`, `fly.toml` and `deploy/` are one deployment: the `sqlite` stack on
a single Machine, with a volume at `/data`. The stack reaches no network for its
backends, so the image, the Machine and the volume are the whole topology. The
volume is what keeps the database, the token signing key and the object store
across deploys and machine stops.

The image is built from the repository root, because it compiles the frontend
workspace under `web/` and the Go workspace `go.work` declares; neither is
inside this directory. `fly.toml`'s `[build] dockerfile` is relative to that
file. The root `Makefile`'s `fly` target passes the root as the working
directory.

**A volume written before the contact-reservation migration is not upgraded.**
The account module's `0003_contact_claim.sql` adds the global unique index on
`authn_pending_contacts` and performs no data migration, so a database whose
existing rows break that index cannot apply it. Recreate the deployment with an
empty volume (`flyctl volumes destroy`, then create it again) and let `seed`
write the accounts and settings once more; the token signing key and
the object store live on the same volume and are recreated with it.

**One-time setup.** The names below are the file's; a fork changes `app` and the
volume's `source` together.

```
flyctl apps create vislake-speed-demo
flyctl volumes create speed_demo_data --app vislake-speed-demo --region sin --size 1
flyctl secrets set --app vislake-speed-demo \
  DEMO_OPERATOR_USERNAME=operator \
  DEMO_OPERATOR_EMAIL=operator@example.com \
  DEMO_OPERATOR_PASSWORD='...' \
  DEMO_DB_ENCRYPTION_KEY='...' \
  DEMO_SMTP_HOST=smtp.example.com \
  DEMO_SMTP_FROM='Demo <no-reply@example.com>' \
  DEMO_SMTP_USERNAME='...' \
  DEMO_SMTP_PASSWORD='...' \
  DEMO_GOOGLE_CLIENT_ID='...' \
  DEMO_GOOGLE_CLIENT_SECRET='...' \
  DEMO_GITHUB_CLIENT_ID='...' \
  DEMO_GITHUB_CLIENT_SECRET='...'
# optional: DEMO_SMTP_PORT (default 587), DEMO_SMTP_TLS (starttls, implicit, none)

# the production environment's secret the deploy workflow reads; GitHub creates
# the environment the first time the deploy job starts, so this runs after that
gh secret set FLY_API_TOKEN --env production --body "$(flyctl tokens create deploy --app vislake-speed-demo)"
```

The deployment carries no development credential. The entrypoint refuses to
start without the operator's username, address and password and the database
encryption key, so the DEV values the sample configurations ship cannot reach a
Machine. `DEMO_OPERATOR_USERNAME` is the name the password login accepts, held
to the account module's username rules: a reserved name or a value outside the
allowed character set fails the seed. `DEMO_OPERATOR_PASSWORD` is held to the
account store's password policy: the declared minimum is the domain's floor of eight
characters, so the operator credential only has to meet that. A deployment
that raises `authn.account.password-min-length` through `seed.settings` must
also raise the credential; the seed writes the setting before it creates the
account, so the policy binds the run that writes the credential. A value
outside the policy fails the seed on the first start. `DEMO_DB_ENCRYPTION_KEY`
is at least 14 bytes and must stay the same for the life of the volume: it
seals columns at rest, and a different key on an existing database makes them
unreadable.

**Registration is open on this deployment.** The image is the default build,
which compiles every capability in and lets the rendered configuration decide
which ones start; `seed.settings` opens
`authn.account.password-signup` and `authn.account.signup`; and
the personal tenant has no switch, so an account that proves its email address
gets a personal tenant. The email loop needs a real relay: the entrypoint
requires `DEMO_SMTP_HOST` and `DEMO_SMTP_FROM`, and treats
`DEMO_SMTP_USERNAME` and `DEMO_SMTP_PASSWORD` as optional (empty means no
AUTH). `DEMO_SMTP_PORT` defaults to 587 and `DEMO_SMTP_TLS` to `starttls`. The
entrypoint refuses a value carrying a double quote, a backslash, a line break
or a control character, because the value is rendered inside a YAML scalar.
Both registration routes are open on a public deployment, so the two per-source
budgets keep the platform defaults rather than the demo seeding its own: a source
address may open ten accounts a minute (`authn.account.signup-ip-limit`) and
send sixty verification messages a minute (`authn.login.ip-limit`). The mail
budgets are the declared defaults too: a walk-through may need to wait out the
per-address window. The baseline testdata and the end-to-end assembly name their own
capabilities in their own configuration, so their runs keep their own feature
sets.

**The anonymous password reset is open on this deployment too.**
`seed.settings` sets `authn.login.password-reset` to `open`; the image's
`authn.emailcode` provides the email channel over the same SMTP carrier, and
the SMS family below provides the SMS channel through the declared
`authn.code.reset` template, so `/password-reset` offers both.

**Phone sign-in runs on the log SMS carrier.** `sms.carrier` is `log` in the
rendered configuration, so the deployment holds no vendor account and every
verification code is written to the process output: a person signing in by
phone reads it from `flyctl logs` (search for `log sms: a verification code
was sent` and read `verification_code`). `seed.settings` opens
`authn.account.signup`, so a first login through a number opens an account,
and `authn.sms.allowed-prefixes` defaults to the empty table, which admits no
number at all — the template names `["+1","+86"]`, so a number outside that
list is refused with `unsupported-region`. Add a prefix before offering the
deployment to another region.

**Google and GitHub sign-in are on the same deployment.** Each application's
identifier and secret come from its own Fly secret; the entrypoint requires all
four, so a deployment that leaves one out refuses to start rather than serving a
method with no credential. A first social login opens an account that carries
only the provider's display name: the address the provider reports is not
written as an identifier, a login way or a contact. Both providers hold a
redirect URI on the deployment, and it is derived from the origin rather than
configured:

```
https://<app>.fly.dev/api/v1/auth/callback/google
https://<app>.fly.dev/api/v1/auth/callback/github
```

A custom domain (`DEMO_PUBLIC_URL`) changes both, so register the pair on the
domain the deployment is reached at. An account that already exists under a
password signs in socially only after it binds the provider in its account
settings: a social login whose provider-proved address matches an existing
account answers `link-required` rather than taking the account over, and a
first social sign-in opens an account that does not carry the provider's
address.

The origin is derived from `FLY_APP_NAME` (`https://<app>.fly.dev`). A custom
domain sets `DEMO_PUBLIC_URL` to its https origin, which is what the WebAuthn
relying party and the gateway's trusted origins are bound to.

Every request reaches the Machine through Fly's proxy, which is the one peer
whose forwarded headers the deployment believes: the template names
`172.16.0.0/16` as the trusted network and reads the client address from
`Fly-Client-IP`. "Behind a reverse proxy" below states the same two settings for
other deployments.

**What a start does.** `deploy/entrypoint.sh` renders
`deploy/fly.yaml.tmpl` into `/data/config.yaml`, replacing the public origin,
its domain and the operator's username, address and password; it takes
ownership of the volume and drops to an unprivileged user; it runs `sqlite
seed` and then hands the process
to `sqlite serve`. Seeding on every start is safe by the command's own contract:
it writes only what is absent, so a restart neither duplicates nor overwrites an
operator's change. `serve` carries the platform baseline's background modules,
so no second process runs.

The template states the endpoint claim table because this deployment keeps the
operations surface on a listener of its own: the compiled defaults put every
endpoint, the ops probes included, on the backend listener, and `fly.toml`'s
readiness check probes `GET /ready` on port 8083. A template that named the
listeners alone would leave that listener with no endpoint claiming it, so the
check would have nothing to reach. The table is written whole because
`http.endpoints` is a container leaf.

The seed keys an account on the login name its entry configures, and an entry
that names both an email address and a username answers to either: the address
is looked up first, then the username beside it. A holder who removes the
seeded address from the account page leaves the account under its username, so a
later start adopts that account as skipped instead of creating a second one, and
the removed address is not written back — the holder's change stands. Only the
account entry has that second name: a `tenants` administrator entry and a
`members` entry name their account by the login name their own entry writes, so
an entry that writes the address names the account by the address.

**Checks.** A rolling deploy gates on `GET /` on the backend listener, which
answers with the embedded bundle's entry document. The readiness signal is the
operations endpoint's `GET /ready` on port 8083, declared as a top-level check
because the operations listener is not a service; top-level checks report
Machine health and gate no routing.

**Deploying.** `.github/workflows/deploy.yml` has a `refuse` job, a `decide` job
and a `deploy` job, and runs only when dispatched by hand. A dispatch on `main`
ships the commit it was dispatched on. A dispatch on any other ref runs only the
`refuse` job, which fails with an error naming the ref and asking for a dispatch
on `main`; `decide` and `deploy` do not run for it, so the run ends red rather
than skipped.

Nothing deploys on a push. `.github/workflows/ci.yml` triggers on
`pull_request`, `merge_group` and `workflow_dispatch`, so `main` runs `check`
only when dispatched by hand. `decide` requires the `check` workflow to have a
completed successful run for the dispatched commit, which it lists through the
Actions API with the workflow's automatic token (the workflow declares `actions:
read`). It counts a run only when its event is `workflow_dispatch`, its branch
is `main`, and it tested the dispatched commit; a push run, a pull-request run
and a run on another branch never count. A commit with no such run, a check
still running, or any conclusion other than success fails the run with an error
naming the runs it found. It then compares the commit with the current tip of
`main`, which it reads from the public origin. It has no deploy secret, no
environment and no concurrency group. When `main` no longer points at that
commit it ends with a notice, so a queued run does not put an older commit over
a newer one.

A tip with no successful dispatched `check` run (its check failed, was
cancelled, was replaced in its concurrency group, or never ran) is deployed by
dispatching `check` on `main` for that commit, then dispatching `deploy` on
`main` once it passes.

`deploy` runs only when `decide` found the commit at the tip and its check
passed. The `deploy`
concurrency group is declared on this job, so only a run whose commit `decide`
found at the tip can take a place in it and replace a waiting deploy. Its first
step reads the tip again, because the job may have waited behind a running
deploy, and skips every later step with a notice when `main` no longer points at
that commit. It then installs go alone through the setup action's `tools` input
(the Makefile runs `go work edit` while it is parsed, and `make fly` uses no other
tool `.mise.toml` pins), installs the pinned flyctl and runs `make fly`, which
builds the image on Fly's remote builder.

The `deploy` job runs in the `production` environment, and `FLY_API_TOKEN` is a
secret of that environment; the one-time setup above scopes it to the app. A
deploy job that reaches the token check while `FLY_API_TOKEN` is not set fails
there, with an error that names the `production` environment and
`FLY_API_TOKEN`; add `FLY_API_TOKEN` as a secret of the `production`
environment. GitHub creates the environment the first time the deploy job
starts, and the secret is added by hand afterwards.

**Rebuilding a deployment the new version cannot start on.**
`deploy/redeploy.sh` is for the case a deploy cannot repair: the new version
crash-loops against the existing database, `flyctl ssh console` cannot attach,
and the volume therefore cannot be emptied from inside. The script deploys
first and keeps the data when the new deployment is healthy, judged three ways.
Health is healthy when every machine is started and both checks `fly.toml`
declares pass within five minutes, read from `flyctl machine list --json` —
the named `ready` check on port 8083 and the service check on port 8080
(`servicecheck-*`, which flyctl generates from `[[http_service.checks]]`). A
machine `auto_stop_machines` left stopped is woken with `flyctl machine start`
and read again, so a stopped machine is not mistaken for an unhealthy one. Only
when the checks cannot be read does the script fall back to polling
`GET /healthz` on the public address, and its output says which route each
attempt used. Health is unhealthy only when a started machine's required check
is still warning or critical after the window; that, and nothing else, leads to
the rebuild. Health is indeterminate when flyctl failed, its output was not
usable, a required check was absent or reported no readable status (unknown,
missing, empty or not a string), a stopped machine could not be woken, or the
public probe did not answer 200; the script then ends the run with "cannot
determine health" and destroys nothing, so a network failure can never take a
healthy deployment's volume. Before it destroys anything the script re-reads
the machine and volume lists, once before the confirmation and once after it; a
read that fails ends the run with "cannot determine cloud state" and destroys
nothing. When the deployment is unhealthy — including when the deploy command
itself failed and may have taken effect in part — it destroys every Machine,
destroys the volume and creates a fresh one, then deploys again; the entrypoint
builds the database on first boot. The final `ssh console` commands print
evidence only: a failure there is reported and does not fail a rebuild that
already succeeded. The rebuild is destructive: the database, the token signing
key under `/data/var` and the object store under `/data/objects` live on that
volume, so all three are lost and every session is invalidated. Unless `--yes`
is given, the script prints that list and waits for the word `rebuild`;
`--dry-run` prints the commands and the decision logic and runs nothing.

The script reads its defaults from `fly.toml` (`app`, `primary_region` and the
mounts entry's `source`) and takes `APP`, `REGION`, `VOLUME`, `BASE`,
`HEALTH_TIMEOUT` and `HEALTH_INTERVAL` from the environment when they are set.
It runs `make fly` directly from the checkout it lives in, so it bypasses the
`deploy.yml` gate that deploys only a commit whose `check` succeeded: running it
is an operational repair, not a deployment path, and it does not replace that
gate.

## Endpoints and guards

The product declares six endpoints, and what this program says about them is
which class of traffic belongs where:

| Endpoint | Traffic |
|---|---|
| `api` | the product's own API, scoped to a tenant |
| `mcp` | MCP servers; their tool calls replay into the target operation's endpoint |
| `account` | a user who has not chosen a tenant yet |
| `admin` | the platform's operators |
| `ops` | probes and documents; `GET /health`, `GET /ready`, `GET /openapi.json` |
| `web` | the frontend bundle; its catch-all route covers the endpoint's whole path space and it carries no other route |

### What each endpoint claims

The dispatch selects an endpoint by the path prefixes the configuration gives
it under `http.endpoints.<name>.prefixes`; the registered routes take no part in
the choice. `server/defaults.go`, compiled into the binary, declares the
table:

| Endpoint | Claims |
|---|---|
| `api` | `/api` |
| `mcp` | `/mcp` |
| `account` | `/api/v1/auth`, `/api/v1/features`, `/api/v1/orgs` |
| `admin` | `/api/v1/system/audit`, `/api/v1/system/auth`, `/api/v1/system/permissions`, `/api/v1/system/settings`, `/api/v1/system/sms`, `/api/v1/system/tenants` |
| `ops` | `/health`, `/ready`, `/openapi.json` (declared explicitly: the endpoint shares the backend listener, whose root the `web` endpoint claims) |
| `web` | `/` |

The table is the product's fixed namespace map, not a description of the
current run: a capability dropped from `baselineServe`, or removed from the
imports altogether, keeps its namespace claimed. `sms.admin` is the example —
the binary imports it for the contract, the baseline runs it in no command (the
end-to-end assembly's `serve` runs it), so `admin` claims `/api/v1/system/sms` even
though the baseline answers no route there. A path under a claim reaches
that endpoint's chain even when no route matches: with no credentials the
gateway refuses it 401, and an admitted caller gets the endpoint's own 404. A
frontend page path must stay outside every non-root claim, or a page navigation
would receive that endpoint's answer instead of the entry document.

Two tests hold the table. `server/claims_test.go` holds every operation of the
served `/openapi.json` and of the merged document `gen` writes to it, so an
operation whose namespace lost its claim is reported; `server/treecheck` holds
the committed `contracts/api.json` to that same document, and runs on every
invocation. The claims case reads the table through the same loader the binary
uses, so it checks the effective configuration — defaults document and file
together — rather than a file's own copy. `server/differential_test.go` removes
routing modules from `baselineServe` one group at a time and compares every
anonymous answer of the variant with the baseline's — byte for byte apart from
`Date` — on both deployment topologies.

### The defaults document and the override documents

`server/defaults.go` is the platform topology: the endpoint table, the endpoint
each capability mounts on, the listener addresses a bare run binds, the
development seed, and the request list the journal records. It is written in Go
and encoded to JSON in its `Data` method, and registered as a `config.Defaults`
resource on the host module, so the loader layers it below the configuration
file a run is pointed at and above each module's prototype defaults. A bare run
needs no configuration file at all: `demo sqlite serve` with no `--config` and
no `DEMO_CONFIG` starts on this document alone. What belongs in it is what every
deployment of this binary shares; a credential, an address, an origin, a path on
disk or a seed is a deployment value and lives in the configuration file.

The configurations under `server/testdata/` (and `server/e2e/config.yaml`)
are therefore override documents: each carries the deltas from `defaults.go`,
the values their deployment chooses, and the backend section at the bottom — not
a second copy of the whole platform table. A copy of this skeleton changes the
delta, not the table.

One rule shapes how far a file can shrink: a **required** input item is
satisfied by the defaults document, and a prototype's field value is not. The
document is the host naming a value on purpose, the same act as writing it in
the configuration file; a prototype value always holds something, so it could
not tell "nobody gave a value" from the zero one. The mounting table therefore
lives in `defaults.go` alone, and no configuration file repeats it.

What a file must still state is the values the document must not carry:

- `http.cors.endpoints`, because the CORS module refuses an empty table when it
  resolves rather than marking the item required in its declaration, and each
  policy needs at least one allow-origin because the library refuses one that
  disables every origin. Its contents name the origins this deployment is
  served from, which differ between deployments.
- `objectstore.fs.root`, which is required and is a path on disk: where a
  deployment keeps its bytes differs per deployment.
- `observability.otlp.endpoint`, which is required and names the collector the
  deployment exports to. `defaults.go` carries no `observability.otlp`
  section: only the `postgres-redis-nats` stack exports through OTLP, and the
  stacks that export to stdout must not start pointed at a collector that is
  not there.
- every credential: a seeded account's password or `password-hash`, the
  database encryption key, a provider's client secret. A credential never
  belongs in a document compiled into the binary.

The required items the document carries — `webui.endpoint`,
`feature.board.endpoint`, `tenant.resolve.endpoints`,
`tenant.resolve.extractor`, `tenant.admission.endpoints`,
`tenant.admin.endpoints`, `authz.guard.endpoints`, `authz.admin.endpoints`,
`authz.self.endpoints`, `audit.admin.endpoints` and
`settings.admin.endpoints` — need not appear in a file. A key in the document
is overridden by the same key in the file, and a container leaf such as
`http.endpoints` is replaced whole rather than merged: the split topology the
differential case exercises writes the full table to move `web` onto a listener
of its own.

Every endpoint hangs on one listener, which each configuration file
declares: `api`, `account`, `admin`, `content`, `web` and the operations
probes share the `backend` listener. A listener is one socket, so the frontend
bundle and the API are same-origin and a browser reaches the API from
the page without CORS. The `http.cors` policy the sample carries is therefore
inert in this stack; it is kept as the starting point for a deployment that
serves the frontend from an origin of its own. A deployment may split the
listener again; the differential case's split topology does, moving `web` and
`ops` onto listeners of their own.

Sharing a listener with the `web` catch-all decides what a path under no
endpoint's static prefix is answered with. On the `backend` listener the `web`
endpoint is the fallback, so such a path is served the frontend bundle. A path
that falls under an endpoint's prefix is not left to the bundle: that endpoint's
chain answers it even when no route registered the path. A mistyped path under
the api endpoint's prefix — `/api/v1`, which its routes establish — therefore
reaches the api endpoint, not the bundle: with no credentials the gateway
refuses it 401, and once admitted the api endpoint answers its own 404 (or its
405 where the path exists but the method is not allowed).

The baseline now ships the guards each endpoint carries; `server/defaults.go`
names the fixed part of that wiring, and no configuration file repeats it:

- The gateway (`authn.gate`) guards `api`, `account` and `admin`. Its ordinary
  routes — login, session, registration, profile — mount on the `account`
  endpoint under `authn.gate.mount.bases.default` (`/api/v1/auth` by default).
  Its platform-management routes — the account-management routes, the enterprise
  provider register and the impersonation records — mount on `admin` under
  `authn.gate.mount.endpoints.system` and `mount.bases.system` (`/api/v1/system`
  by default), because they are decided in the platform domain and the endpoint
  is outside both tenant layers. An impersonation record's path carries the
  tenant (`/api/v1/system/tenants/:tenant/impersonations`), but the tenant is
  the data the record is confined to, not the policy domain. The
  tenant-management routes — membership, invitations and identity providers —
  mount on `api`, under `authn.gate.mount.endpoints.tenants` and
  `mount.bases.tenants` (`/api/v1/tenants` by default), because they are decided
  in that tenant's policy domain and have to meet `tenant.resolve` and
  `tenant.admission`; the endpoint's `/api` claim covers the namespace. The
  login flow is delivered as a
  session cookie: the frontend's login flow
  requests `delivery: 'session'` (and `@speed/auth-core` forces it), so a
  completed login answers `{state: 'authenticated', session: {id, expires_at}}`
  with a `Set-Cookie` and no token pair, and a page reload stays signed in by
  re-reading `GET /api/v1/auth/session`. The delivery set is a runtime setting
  (`authn.login.delivery-modes`, default `["session","token"]`), not a
  configuration item, so it is narrowed through the settings surface rather
  than `testdata/`; this host's frontend already requests session for every
  login.
- Tenant resolution (`tenant.resolve`) and admission (`tenant.admission`) guard
  `api`; the authorization guard (`authz.guard`) enforces `api`; the rate
  limiter's quota layer (`ratelimit`) limits `api`, and its address shield
  (`ratelimit.address`) guards `account` -- a coarse per-source request cap
  before identity is settled, not a per-recipient send limit. Admission's list
  is a subset of resolution's. Resolution reads
  the tenant from the request's `X-Tenant` header (the header extractor
  `tenant.resolve.extractor` names; the header name itself is the module's own
  default), so an `api` call without that header is refused 404 -- the tenant is
  not a claim of the access token, it is a request-time routing fact the caller
  must announce. The frontend does exactly that: the client built in
  `bootstrapSpeedApp` announces the host's current tenant as `X-Tenant` (its
  `tenantProvider`, wired from `starters/demo/web`), read per attempt.
- The platform's management surfaces mount on `admin`: the roster
  (`tenant.admin`), the authorization catalog (`authz.admin`), the settings
  surface (`settings.admin`) and the journal's query routes (`audit.admin`).
- The tenant-management route set decides each action in its handler through
  `authn.Decider`, so `server/management.go` (`management.access`) registers it
  open on the authorization guard's declaration surface: `api` carries the
  guard, whose closed default would otherwise refuse every one of those routes
  403 before a handler ran. `claims_test.go` holds the list to the merged
  document `gen` writes in both directions.
- The caller's own permission read (`authz.self`) mounts on `api`: every
  authenticated caller may read the permissions it holds in the platform domain
  and in the request's tenant, and the frontend attaches both sets to the
  session from that answer.
- The feature document (`feature.board`) mounts `GET /api/v1/features` on the endpoint
  `feature.board.endpoint` names — `account` in `defaults.go`, which
  the gateway guards, which resolves no tenant, and whose listener claims
  `/api/v1/features`. It publishes only to authenticated callers: a process with no
  authentication gateway fails to start rather than expose the document, and an
  anonymous request receives the gateway's own 401. The document names what this
  process serves, so `sms.admin` — imported for the contract and run by no
  baseline command (the end-to-end assembly's `serve` runs it) — is absent from the
  baseline's document.
- The notification surface (`notification.inbox`, `notification.stream`,
  `notification.preferences`) mounts on `api`. The capability declares no
  permission point of its own, so its routes carry no gate and the authorization
  guard, whose default is closed, would refuse each one 403. The host closes that
  gap itself: `notification.access` (`server/notification.go`, named in
  `baselineServe`) registers the notification routes open on the guard's
  declaration surface, so the gateway still authenticates, the guard admits, and
  each handler answers for the caller. They are open rather than on a permission
  because they are scoped by the caller's identity — the inbox and the stream
  read the caller's own account — and not by anyone's permission. The preference
  routes read a recipient the host names on the request context
  (`preferences.WithRecipient`), and `notification.access` names it in every
  assembly, whether or not the notification fixture runs: `wireDemoRecipient`
  registers the layer `notification.access.recipient` on the `api` endpoint in
  the recording stage — inside the authentication gateway, so the identity is
  already on the context, and outside the authorization guard — that copies the
  authenticated caller's effective account (the impersonated one while
  impersonating) onto the context. A request with no identity is left
  untouched, so an anonymous caller is still refused before the preference
  handler runs. The baseline's matrix lists the ownership types and the
  fixture's `demo.notice`, so a baseline member writes preferences too;
  `TestTheNotificationSurfaceIsReachable` holds that write with the fixture off.
- **The personal tenant is a platform module the host assembles**
  (`pkg/tenant/personal`, module name `org.personal`, named in
  `baselineServe` and in the `seed` command). It implements
  `provisioning.AccountProvisioning`, `authn.AccountLifecycle` and
  `tenant.KindResolver`. The host writes no
  policy body of its own. There is no switch: the module is always in force
  when assembled, and the account's transaction writes its personal tenant.

  `ProvisionAccount` runs inside the account's transaction and writes five
  pieces: the tenant row, the creator's membership (source `personal`), a
  non-builtin `tenant-admin` role, that role's grants converged to the
  allowlist the module declares (its business-resource set less membership
  and identity-provider management — the set is empty here because
  neither the notification surface nor the object store declares a permission
  point), and the account's binding. The tenant's identifier is
  `personal-<account-id>`; its name is the account's username. A user account
  always has a username; the seam refuses an empty one with
  `ErrUsernameMissing` and no derived name exists. A service account writes
  nothing. The status and deletion hooks
  follow the account after its commit, and the deletion hook winds the tenant
  down when the transaction's own tombstone has not already done so.
  `ProvisionAccountDeletion` clears the account's bindings, deletes the
  tenant-admin role and writes the tombstone in the account's transaction, so
  the name is retained and the username is never reused.

  The same module delivers `tenant.KindResolver`. It compares a row's
  identifier with the caller's own derived `personal-<account-id>` exactly, so
  the caller tenant read answers `personal` for that row and `business` for
  every other tenant, another account's personal tenant included. There is no
  separate kind module: the resolver is one of the three capabilities the
  module provides. The host's prefix checks — the write guards, the
  provisioner's builtin exemption and the seed's skip — all call the module's
  exported `IsPersonalTenantID`, so the prefix is spelled once.

  The personal tenant has no HTTP route: the account's transaction is the
  guarantee that it exists, and an unverified account gets it like any other.
  Registration verification limits what the account may do inside the
  organization, not whether the space exists. The tenant frame settles the
  current tenant from the caller tenant list, where the account's personal
  tenant is one row. A
  registration completed through SMS lands on `/` (the tenant home) when the
  personal-tenant feature is served and on `/account` otherwise. A registration
  completed through a social or enterprise provider always lands on `/` (the
  tenant home), whether or not the feature is served. A password registration
  lands on `/account?verify=1` in either case. From an invitation link, an SMS
  registration stays on that link's accept page instead of navigating, and a
  social or enterprise callback returns to that invitation path. The
  verification notice is rendered by the account surface independently of the
  tenant list.
- **Self-service organization creation is a platform module the host
  assembles** (`pkg/tenant/selfcreate`, registry name `org.create`, named in
  `baselineServe`). It mounts `POST /api/v1/orgs` on the account endpoint and
  declares the conditional feature `org.create`; the switch is
  `org.create.enabled` in the defaults document, and a deployment that turns it
  off gets the account endpoint's own 404 on that path. The host writes no
  creation logic: the module owns the eligibility checks, the name and profile
  shape, the two account bounds, the thirty-second creation lock and the audit
  row. The host's `tenant.Provisioner` writes the tenant, its `tenant-admin`
  role and the creator's membership and binding; the membership source is
  `initial`, which the host reserves for a tenant's creator and keeps apart
  from the `admin` source of later additions. The two numeric limits are
  platform runtime settings declared by the module, not host configuration.
  The personal tenant has no route of its own; the account's creation
  transaction writes it.
- **The tenancy policy seams** are the host's answers to what the tenant and
  authorization capabilities leave open (`server/tenancy.go`, named in
  `baselineServe` and in the `seed` command). The module provides
  `authz.MembershipChecker` (whether an account is an active member of a tenant,
  read from `authn.Memberships`; a subject of the static credential table is the
  exception — it is an operator the deployment configured, holds no membership
  row and answers true), `tenant.WriteGuard` (the system tenant and every
  personal tenant reject a disable or a delete), `authn.MembershipGuard` (a
  personal tenant refuses every membership removal, and an ordinary tenant
  refuses the removal that would leave it with no tenant-admin binding; its
  `Lock` takes the host's `authz.TenantLock` — an in-process per-tenant
  semaphore on SQLite, a session-level advisory lock on PostgreSQL — so the
  check and the removal's commit are one serialised step),
  `authz.TenantLock` (the same object the policy module takes as its binding
  delete's lock, so `authz.Manager.DeleteBinding` and both guards exclude each
  other; `MembershipLock` answers this product so the account module takes the
  one object once for a removal), and `tenant.Provisioner` (a tenant opens with
  its creator as its first tenant-admin: the tenant-admin role, every declared
  permission and the creator's binding are written before the roster row, and a
  refused roster row removes them).
  `tenant.admin` requires the guard and the provisioner, and the policy module
  consults the checker before binding `platform-admin` in the platform domain,
  so a serve assembly names this module or does not start. The membership guard
  stands beside the policy module's own: the account module asks every guard and
  any refusal refuses the removal. Account deletion does not go through that
  call, so it consults neither guard and can leave an ordinary tenant with no
  tenant-admin binding until a new one is written. The personal domain is
  recognised by the personal module's exported `IsPersonalTenantID` (`personal-`);
  that prefix is the module's, not this host's policy, and the host calls the
  same function rather than spelling the prefix itself. The platform passes
  plain tenant identifiers and defines no tenant kind.
- **The policy write guard** (`authz.WriteGuard`) refuses every role, grant and
  binding write in a domain whose identifier starts with `personal-`. It is a
  module of its own (`host.tenancy.policy-write`, named in `baselineServe`)
  because `tenant.WriteGuard` and `authz.WriteGuard` both declare a `Denied`
  method, which one Go type cannot carry twice. The personal tenant's own
  tenant-admin holds no membership-management permission, so that space cannot
  grow a second member through either the membership route or the policy one.
- The journal (`audit.journal`) records the requests its `requests` list names
  on the endpoints its `endpoints` list names. The sample files name no request
  route (`requests: []`): the object store's routes are gone, and the writes a
  copy would otherwise sample are recorded at their own seams. A read the frontend polls on its own
  (the profile, the session, the impersonation status) would write a row per
  poll and bury the changes worth finding, and a route whose action the
  capability already records at the seam (login, impersonation, the
  account-management actions) would record one fact twice.
- `ops`, `web` and `content` carry no gateway: the operations surface serves
  probes and the document, the frontend bundle is static, and the content
  endpoint serves token-bearing byte addresses, where the token itself is the
  credential.

Which guards each endpoint carries is configuration, and where a module mounts
its routes — the two endpoint lists on the tenant layers, the guard's list, the
journal's requests — is a decision to revisit as a product's own routes grow.
`pkg/http` is where the endpoints and their chains are declared and configured;
the operations surface is `pkg/ops`, which mounts its three routes on the
endpoint `ops.endpoint` names and expects no guard there.

### Behind a reverse proxy

A deployment reached through a reverse proxy reads the client address from a
forwarded header, and does so only when the peer is a network the configuration
names. `http.trusted-proxies` and `http.remote-ip-headers` are module-level
defaults: every endpoint inherits both, and an endpoint overrides either by
naming its own under `http.endpoints.<name>`, an explicit empty list included:

```
http:
  trusted-proxies: ["127.0.0.1/32", "::1/128"]
  remote-ip-headers: ["X-Forwarded-For", "X-Real-IP"]
```

Both are empty by default, which trusts nobody: the client address is then the
connected peer, so no client can choose its own reported address with a header.
The setting decides which addresses are believed; it is not an authentication
boundary.

The shape is the same for every proxy, and only the values differ:

- **A proxy on the same host**, nginx included: trust `127.0.0.1/32` and
  `::1/128`. `remote-ip-headers` may be left out: the default order, which the
  snippet above writes explicitly, reads `X-Forwarded-For` and then
  `X-Real-IP`, the two headers nginx writes
  (`proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` or
  `proxy_set_header X-Real-IP $remote_addr;`).
- **An AWS ALB**: trust the CIDRs of the subnets the load balancer's nodes sit
  in, never the whole VPC — every host in a trusted CIDR may write the header.
  Read `X-Forwarded-For`, which the load balancer appends the client address
  to. An entry is skipped from the right while it is a trusted address, so the
  first untrusted one from the right is the client.
- **Cloudflare**: trust the ranges Cloudflare currently publishes — take them
  from Cloudflare's own list, which changes — and read `CF-Connecting-IP`. The
  origin must also restrict ingress to those ranges, or the trusted list only
  reaches as far as the host's firewall.
- **A container**: trust the network the proxy container is on. A default
  bridge shared with unrelated containers is a network those containers occupy
  too.

Trusting a range another workload also occupies hands the header to that
workload: each host in the range can claim any client address. List only
networks the proxy alone occupies, and take the narrowest one that covers it.

### Re-authentication and impersonation on a fresh copy

The baseline names two factor kinds, TOTP and WebAuthn, and the second one is
here for the step-up. A step-up (`purpose: 'step-up'`) asks for a factor whose
authentication methods are disjoint from the session's, so an operator who
signed in with password and TOTP carries a session that proved `otp` and cannot
raise itself with another TOTP. WebAuthn's method (`webauthn`) is disjoint from
it, so the step-up start answers a `factor` step offering the passkey, and its
completion elevates the session (`Sessions.Elevate`), re-running the step-up-gated
write the operator tried -- an account-status or factor write, or an impersonation
start.

Both halves of the WebAuthn ceremony are in the bundled frontend. `@speed/auth-ui`,
`@speed/account-ui` and `@speed/admin-ui` each drive the browser's WebAuthn
ceremony (`navigator.credentials.create` for a registration, `navigator.credentials.get`
for an assertion) from the step's own public-key options and report the credential
it returns: the enrollment wizard registers a passkey, and the step-up dialog
presents an assertion, both against whatever platform or roaming authenticator the
browser has. The second factor kind -- WebAuthn beside TOTP -- is what makes the
step-up start answer a factor step rather than refuse for want of one.

Two things order a hand-run of the sequence. The passkey has to be enrolled
*before* the session that raises itself: a step-up accepts only a factor enabled
before the session's authentication time, so a passkey enrolled under a session
is not offered to that same session. And the write has to be attempted with a
session that is no longer fresh: the gate is a fresh local multi-factor, its
window is the setting `authn.mfa.recent-window` (ten minutes by default), and a
just-completed multi-factor sign-in satisfies it directly, so the dialog appears
only once the window has passed.

Impersonation carries one gate of its own: its actor must hold an active
non-SMS factor activated at least `authn.mfa.sensitive-min-age` before now. The
declared default is 24 hours; the sample configurations lower it to the
setting's domain minimum of 1h for local demonstration, and production keeps
the declared default. A factor enrolled minutes ago still cannot start an
impersonation — it has to mature for an hour under the samples — so a baseline
copy cannot demonstrate a started impersonation on the day it is seeded, and a
step-up does not shorten that wait. The end-to-end assembly is the one
exception: `server/e2e/factorseed` writes the operator's TOTP factor and
backdates it past the minimum, so the journey is walkable from a fresh
end-to-end database; when a spec opts in with `seedMemberTOTP`, it also writes
the `acme` member's TOTP factor (see "The end-to-end assembly's impersonation
fixture").

## The stacks

A stack names a database engine, a key-value backend, an event backend and a
telemetry export backend. They are built by one function (`addStack`), so what
tells two of them apart is the table in `main.go` and nothing else:

| Stack | Engine | Key-value | Event | Export |
|---|---|---|---|---|
| `sqlite` | `db.sqlite` | `kv.memory` | `event.memory` | `observability.stdout` |
| `sqlite-memory` | `db.sqlite` | `kv.memory` | `event.memory` | `observability.stdout` |
| `postgres` | `db.postgres` | `kv.postgres` | `event.postgres` | `observability.stdout` |
| `postgres-redis-nats` | `db.postgres` | `kv.redis` | `event.nats` | `observability.otlp` |
| `postgres-nats-redis` | `db.postgres` | `kv.nats` | `event.redis` | `observability.stdout` |
| `postgres-memcached-nats` | `db.postgres` | `kv.memcached` | `event.nats` | `observability.stdout` |

`sqlite` and `sqlite-memory` name the same modules and are still two stacks: the
database the first's configuration points at is a file under `var/`, and the
second's is the process's own, gone with the run that opened it. The table does
not show that difference and the configuration does — it is the one pair of rows
here whose distinction lives in `testdata/` alone. Sign in on `sqlite`; use
`sqlite-memory` to exercise the assembly and the probes, where nothing written is
meant to outlive the process.

The set is closed: a stack a product adds is a row in the `stacks` table, and a
configuration under `server/testdata/` to go with it.

The engine is named on the stack node, so every command under the stack runs it.
The key-value, event and export backends are named on the individual commands
instead, because `migrate` runs the engine alone: a backend named on the stack
node would run in `migrate` too, putting an input item and a reachability the
pre-deployment job has no use for.

## The commands

Under every stack:

- **`serve`** runs the whole lifecycle and accepts traffic: the entry point, the
  platform baseline (`baselineServe` in `main.go`), the stack's two backends and
  the telemetry providers.
- **`worker`** runs the background capabilities — the roster, settings, the
  audit journal, the job queue and its scheduler, and the outbox relay, beside
  the two backends and the telemetry providers — with no HTTP entry point
  (`baselineWorker` in `main.go`). The audit journal is part of the worker
  baseline because background paths write audit rows: the account-deletion
  cleanup and the personal tenant's create and delete in the event compensation.
  A run with no entry point serves no request, so request capture is skipped
  while statement- and record-level capture continue; an endpoint name the
  entry point does not declare is still a startup failure where the entry point
  is present. A module whose routes or request lists are read wherever it runs
  belongs to `serve`, which stands the entry point up.
- **`migrate`** runs the engine alone and reaches every module's declarations to
  build every table.
- **`seed`** writes the accounts under `seed.accounts`, each with the credential
  it is given — a plaintext `password` or a `password-hash` — always registers
  the system tenant, registers the business tenants under `seed.tenants` with
  their administrators, writes the memberships under `seed.members`, and writes
  the runtime settings under `seed.settings`. Each tenant entry gives `name`,
  `admins` and optionally `settings`; every named administrator gets a membership
  and the tenant-admin role in that tenant's domain, with the first entry written
  first, and each `settings` pair is written into that tenant's layer through the
  same store, so its key and value are held to the declaration as the global
  list's are. An account marked
  `platform-admin` becomes a member of the system tenant and holds
  `platform-admin` in the platform domain plus `tenant-admin` in the system
  domain; a business tenant never receives `platform-admin`, which exists only in
  the platform domain. A member names a tenant under `seed.tenants` and an
  account under `seed.accounts`, and it is active unless it carries
  `suspended: true`; a tenant or an account the configuration does not declare,
  a tenant with no administrator, and one pair declared twice fail the command
  before it writes anything, with the entry named. The system tenant is
  registered in the module's `Init`, before the policy module's `Start` checks
  the roster for it; it must not be listed under `seed.tenants`, because the
  command writes that row itself and an entry naming it would claim an
  administrator for a row the command already owns. The administration roles are created,
  their grants are written through the seeding surface (`authz.Seeder`), and they
  are then marked builtin in every domain they exist in: the management surface
  refuses to rewrite them, delete them or change their grants, because deleting
  one would revoke every permission it carries with no command to put it back.
  The seeding surface only adds: a permission a module declares after the mark is
  added to the role on the next run, and an existing grant is never removed or
  rewritten. The memberships are written through `authn.Memberships.Put`, so an
  account that is missing or deleted is refused by the seam. A membership is
  written only while the run is creating its account, or when it is the
  membership that carries a declared administrator's binding; an account that
  already exists keeps whatever memberships the operator gave it, so an
  addition, a suspension, a resume and a removal all survive every restart and
  are never written back to the declared state. An existing membership is
  reported as skipped and its row — its state, its source and its SSO exemption —
  is left untouched. It is idempotent: an account, a tenant, a membership, a
  role, a grant or a binding already there is left as it stands and reported as
  skipped, so a re-run writes nothing — and a re-run after the process gained a
  permission writes exactly that grant. The one existing role it corrects is the
  administration roles' `builtin` mark: a role an earlier seed wrote without it
  is marked once its grants are in place, because that mark is what keeps the
  role off the admin's delete control. Nothing else is touched, and an account,
  a tenant, an administrator or a membership the configuration no longer names
  is neither disabled, demoted nor deleted. It drives to `StageStart`, past the
  migrations, so a database that was never migrated is one it can seed in a
  single command. A role and a binding come from here because no migration writes
  one: who a deployment's administrators are is the host's answer, and this
  command is where this host gives it.
- **`gen`** merges the OpenAPI fragments the modules declare into one document
  and writes it out, either to the file `-o` names or to standard output; the
  document's title and version come from `--title` and `--version`, defaulting to
  the program's name and version, and its description and servers come from
  `--description` and the repeatable `--servers`, defaulting to this host's own
  declaration of itself. With `--features PATH` it also writes the
  feature vocabulary — every `feature.Spec` the binary's imports reach, sorted by
  name, each with its name, declaring module and whether it is conditional — as
  `contracts/features.json`. It drives to `StagePrepare`, so it binds no port and
  constructs no module: it reads the same static declarations the operations
  endpoint serves, through the same pure function (`pkg/ops/openapi`), and the
  vocabulary from the same declaring set.
- The **command groups** are where a product's one-shot operations hang. The
  skeleton ships one placeholder group (`example`) with two leaves, one that
  stops at `Init` (a read) and one that goes to `Start` (a write); a product
  replaces the leaves' actions and words with its own.

## Where to change what

- **A new business module**: write it under `server/modules/` the way every
  module in this repository is written — a descriptor registered from an `init` —
  and name it on the commands in `server/main.go` that run it. The import is the
  wiring.
- **The platform roster**: `baselineServe` and `baselineWorker` in
  `server/main.go` are the core a product grows from, and `capabilityModules` in
  `server/capabilities.go` is the compile-time ceiling named by `serve`. A
  module dropped from the ceiling is a capability no run can carry; a module
  added is one every build compiles in, which starts wherever its configuration
  lets it. Adding a platform module that declares migrations to `server/main.go`
  or `server/capabilities.go` also adds its import to
  `server/internal/demomigrations`, because the narrow assemblies register the
  demo's migration declarations from the process registry; the package's
  equal-to-the-demo test fails until it does. Shared topology goes in
  `server/defaults.go`, a deployment value in `server/testdata/`.
- **A new endpoint, guard or backend on an endpoint**: the endpoint is a
  constant in `server/host.go` and an entry under `http.endpoints` in the
  configuration; which modules guard it is the `Include` list of the command in
  `server/main.go`.
- **A new stack**: a row in the `stacks` table and a configuration under
  `server/testdata/`.
- **The frontend**: `web/`. Its build writes the bundle into `server/dist`, which
  the Go side embeds and serves through `pkg/webui`; the Go side changes only if
  the bundle's shape changes.

## Boundaries

- **The common pieces are taken from `pkg/`, not copied back in.** The
  operations surface is `pkg/ops` and its merge is `pkg/ops/openapi`; the
  frontend host is `pkg/webui`; a module that needs a logger names it through
  `pkg/log.NamedFor` rather than reaching for the process default. This program
  writes none of those and changes none of their contracts.
- **No business domain.** The skeleton carries no users, tenants, orders or any
  other domain type. A product's domain lives in `server/modules/` and on the
  command groups' leaves.
- **The command tree is this program's alone.** No module declares a command or
  learns which one runs it; adding one is an edit to `server/main.go`.
- **`server/main.go` writes the assembly, not the module contracts.** It calls
  `config.App`, `core.Module` and `core.Registry` and changes nothing about
  them; a module's own `AGENTS.md` is its contract.

## Running the checks

This directory carries its own `Makefile` — `make help` lists what it runs, and
`make check` runs all of it, the frontend first and the Go program second
because the Go build embeds the bundle. That file is the product's entry point:
a tree lifted out of the repository has nothing above it, so its build, test and
lint commands live there.

Two of its legs take an input a copy supplies and this repository does not:
`web-install` installs the frontend's dependencies where the frontend package
sits (inside the repository that package is a member of the workspace under
`web/`, whose single lockfile the repository's install goes through instead),
and `lint` reads the nearest `.golangci.yml` upward from the module directory
(this repository keeps one at its root).

**Inside this repository the entry point is the root Makefile.** `make check`
from the repository root covers this module through `go.work` like every other
module, and the frontend legs run as part of `make web-check`. A single leg
against this module alone is `make -C starters/demo <target>`.

The repository's own build leg adds a `GOWORK=off` build beside the workspace
one. That is the standalone build: a copy dropped outside this repository
resolves `pkg` from its released version, so its `go.mod` and `go.sum` have to
carry every dependency the imports reach.

The tests build the program once and run it as a real child process: they run
`seed` and then `serve` on the `sqlite-memory` stack, with a file locator so the
two processes share one database, read the probes and the merged document, and
read two of the identity system's own routes to hold that the baseline is
assembled and not only the infrastructure it began with. The `sqlite-memory`
stack needs nothing installed; the other four need the backends `compose.yaml`
brings up and are not exercised by the suite.

The checks that read files outside the module root live in `server/treecheck`:
the committed contract artifacts, the frontend's prefix manifest, the deployment
template and the entrypoint. The root Makefile's unit test legs always run that
package, while the main package stays cacheable; the `TestTheDeployTemplate`
cases the main package keeps, because they decode the rendered template in
process, are run from `treecheck` through the main package's own test binary.
In a tree copied out of this repository `server/treecheck` cannot reach
`contracts/`: a copy carries no such directory, so the committed-artifact cases
report the missing artifact there.
