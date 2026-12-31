package authn

import (
	"errors"

	"github.com/vislake/speed/pkg/authn/internal/model"
)

// ContactRequiredProblemType is the Problem.Type a surface writes when it
// refuses an account that holds an email address it has not proved.
// It is the authentication capability's code, exported so the management faces
// of other capabilities and a host's own surfaces answer with one value rather
// than a copy each. A surface pairs it with its own status — the capability's
// handlers answer 403 where the refusal is a permission denial, and a host may
// answer 409 where the refusal is a state a client navigates on — but the type
// identifies the same fact on every surface.
const ContactRequiredProblemType = "urn:speed:authn:contact-required"

// ImpersonationRestrictedProblemType is the Problem.Type a surface writes when
// it refuses a write made while an operator acts on behalf of a member.
// It is the authentication capability's code, exported so the management faces
// of other capabilities and a host's own surfaces answer with one value rather
// than a copy each.
const ImpersonationRestrictedProblemType = "urn:speed:authn:impersonation-restricted"

// The failures this capability directory judges for itself. A caller tells
// them apart with errors.Is, and every wrap on the way out uses %w so the
// chain stays whole.
//
// The set is closed over what this capability directory produces: a newly
// judged class of failure either joins one of these or earns another, and none
// of them is invented for a failure that merely passed through. A backend's own
// errors are its own to name; the gateway carries them out unchanged.
//
// Two sentinels are declared beside the shape they belong to rather than here:
// ErrInvalidAccountID with AccountID, and ErrThrottled with Throttle. What is
// declared here is what has no shape of its own to sit beside, whether it is
// judged at startup or while serving: ErrBusy is raised by the password
// derivation governor, an internal package that imports this one and so cannot
// hold the declaration, and ErrInvalidArgument is raised by the attribute checks
// of the model package, which imports nothing of this directory.
//
// Taking up the configuration reader is the exception that stays outside: a
// reader that is not there means the host never supplied one, which is core's
// ErrMissingProvider and is carried out as it stands. The fix is the host's,
// not a defect this capability directory judged.
var (
	// ErrNoRouter reports that Init found no HTTP entry point to register
	// on. The fix is to write the entry implementation's module name into
	// this command: a command that includes authentication and no entry
	// point has nothing to authenticate.
	ErrNoRouter = errors.New("authn: no HTTP entry point in this command")

	// ErrNoVerifier reports that Init took up no credential-verifying
	// backend. The fix is to write the chosen backend's module name into
	// this command: a backend that was named but cannot start has already
	// stopped the startup with its own failure, so reaching here means no
	// backend was named at all.
	ErrNoVerifier = errors.New("authn: no credential-verifying backend in this command")

	// ErrClaimConflict reports two backends claiming the same carrier key:
	// one name reported by both, one authentication scheme or one cookie name
	// declared by both, or two non-empty account prefixes of which one begins
	// with the other. The failure names both backends and the key they
	// collide on. The fix is to change one of the two declarations.
	ErrClaimConflict = errors.New("authn: two backends claim the same name, scheme, cookie or account prefix")

	// ErrInvalidClaim reports a backend declaring something whose own shape is
	// wrong: an empty name or one not spelt [a-z0-9][a-z0-9.-]*, a scheme that
	// is not an RFC 9110 token, a cookie name that is not a cookie name, no
	// carrier at all, an account prefix a backend may not declare, or, for the
	// static credential table, an empty table, an entry name that is not one,
	// or an entry that cannot be read, which also wraps static.ErrMalformedHash
	// so that either sentinel matches with errors.Is. The failure names the
	// backend and what is wrong.
	ErrInvalidClaim = errors.New("authn: a backend's declaration is not well formed")

	// ErrInvalidConfig reports a configuration a module cannot run on: an
	// empty endpoint list, an endpoint named empty or twice, the wildcard "*"
	// written beside a named endpoint, a call budget or in-flight width that
	// is not positive, or an endpoint for authentication routes that the
	// tenant admission layer guards. The failure names the configuration item
	// to correct.
	ErrInvalidConfig = errors.New("authn: the configuration holds a value it cannot run on")

	// ErrUnknownEndpoint reports an endpoint name the entry point does not
	// have, written either into a configuration list or into a route
	// registration. The fix is to correct the name, or to declare that
	// endpoint in the entry point's configuration.
	ErrUnknownEndpoint = errors.New("authn: endpoint name is not one the entry point declares")

	// ErrExemptionUnguarded reports a route registration, Exempt, Optional or
	// Impersonable, on an endpoint the gateway does not guard. Left
	// unreported the registration would be swallowed: the direction is
	// closed, but nothing would say so. The fix is to write the endpoint
	// into the gateway's endpoint list, or to move the registration.
	ErrExemptionUnguarded = errors.New("authn: route registration lands on an endpoint this gateway does not guard")

	// ErrAccessConflict reports one route, the same endpoint, method and
	// path, registered both Exempt and Optional, or both Exempt and
	// Impersonable. The fix is to drop one of the two.
	ErrAccessConflict = errors.New("authn: one route is registered with two access levels that exclude each other")

	// ErrRoutesUnconfigured reports a module that mounts routes finding no
	// endpoint to mount them on: none is configured and the entry point
	// declares not exactly one endpoint, zero or several. The fix is to
	// configure the mount endpoint.
	ErrRoutesUnconfigured = errors.New("authn: no endpoint is configured to mount routes on")

	// ErrRoutesUnguarded reports the endpoint authentication routes are
	// mounted on not being one the gateway guards. The fix is to write it
	// into the gateway's endpoint list.
	ErrRoutesUnguarded = errors.New("authn: the endpoint for authentication routes is not one the gateway guards")

	// ErrInsecureConfig reports a public base URL that is not https and whose
	// host is not a loopback one, or a same-site setting that is none. No
	// setting lets a deployment give either protection up. The fix is to serve
	// the deployment over https, or to choose lax or strict.
	ErrInsecureConfig = errors.New("authn: the configuration weakens a protection the deployment cannot run without")

	// ErrBusy reports that a password derivation was refused because the
	// limit on concurrent derivations or on their memory was reached. The
	// attempt did not verify anything. A gateway that finds it inside the
	// cause of an Unavailable verdict answers 503 with Retry-After: 1, which
	// no other cause of a 503 carries.
	ErrBusy = errors.New("authn: password derivation capacity is in use")

	// ErrDrainTimeout reports that Close had waited the call budget for the
	// calls inside a backend and some were still there. The calls go on
	// running; what Close gives up is the wait, so that a backend which has
	// stopped answering cannot hold the whole shutdown open.
	ErrDrainTimeout = errors.New("authn: backend calls were still in flight after the call budget")
)

// Startup failures of the modules beyond the gateway. Each ends the start and
// names what is missing or wrong, never a secret.
var (
	// ErrNoEncryptionKey reports that the round trip through an encrypted column
	// failed its self-check: the database module's root key is missing or
	// unusable. The fix is to give the database module an encryption key.
	ErrNoEncryptionKey = errors.New("authn: no usable encryption key for the encrypted columns")

	// ErrInvalidKey reports a signing or verification key that cannot be used: a
	// key file that cannot be read, a type that does not match the algorithm, an
	// RSA key under 2048 bits, a repeated key identifier, or no key at all. The
	// failure names the file.
	ErrInvalidKey = errors.New("authn: a signing or verification key cannot be used")

	// ErrNotMigrated reports that a module's Start found none of its own tables.
	// The fix is to include the module statically in the command that applies
	// the migrations, which is IncludeAllDeclarations.
	ErrNotMigrated = errors.New("authn: the module's tables do not exist")

	// ErrMethodConflict reports two login methods with one name. The failure names
	// both.
	ErrMethodConflict = errors.New("authn: two login methods have the same name")

	// ErrFactorConflict reports two second factors of one kind. The failure names
	// both.
	ErrFactorConflict = errors.New("authn: two factors are of the same kind")

	// ErrNoLoginMethod reports that the login engine was taken in with no login
	// method. The fix is to name a login method's module in the command.
	ErrNoLoginMethod = errors.New("authn: no login method in this command")

	// ErrNoFactor reports that the multi-factor module was taken in with no
	// factor while global-required is set, or while accounts in the store have
	// registered a kind that no module implements. The fix is to name the missing
	// factor's module.
	ErrNoFactor = errors.New("authn: no factor for what the multi-factor policy requires")
)

// Failures of the account interfaces. The messages name a class and never a
// value the caller supplied.
var (
	// ErrAccountNotFound reports an account that does not exist, a tombstone
	// included. Outwardly it is merged into login-failed, or a 404.
	ErrAccountNotFound = errors.New("authn: account not found")

	// ErrAccountExists reports an identifier, a login name or a binding that
	// breaks a uniqueness constraint, which gorm.ErrDuplicatedKey reports the same
	// way on both engines. Outwardly it is a 409.
	ErrAccountExists = errors.New("authn: account, identifier or binding already exists")

	// ErrContactTaken reports an email address another account has reserved or
	// holds. A reservation is the row a self-registration writes before the
	// address is proved, so the failure says the address is no longer available
	// rather than that an account with the same name exists. Outwardly it is a
	// 409 email-taken.
	ErrContactTaken = errors.New("authn: the contact is reserved by another account")

	// ErrInvalidCredentials reports an unknown identifier, a wrong password, a
	// wrong code, a disabled account or an account with no password, all in this
	// one value. Outwardly it is a 401 login-failed.
	ErrInvalidCredentials = errors.New("authn: invalid credentials")

	// ErrPasswordPolicy reports a password the policy refuses: too short, too
	// long, equal to the person's own identifier, below the OWASP floor, or equal
	// to the current password. Outwardly it is a 400 bad-request.
	ErrPasswordPolicy = errors.New("authn: password does not meet the policy")

	// ErrInvalidIdentifier reports an identifier that does not normalize: a
	// username, an email address or a phone number of the wrong form. Outwardly it
	// is a 400 bad-request.
	ErrInvalidIdentifier = errors.New("authn: identifier is not well formed")

	// ErrUsernameReserved reports a username the system keeps for itself, in the
	// built-in list or in the names a deployment appended through
	// authn.account.reserved-usernames. It is a value that may not be used, not a
	// value another account holds, so a caller tells it apart from
	// ErrAccountExists; it is also told apart from ErrInvalidIdentifier, whose
	// class is a value that does not normalize. Outwardly it is a 400 bad-request,
	// the same answer a malformed identifier gets.
	ErrUsernameReserved = errors.New("authn: username is reserved")

	// ErrInvalidArgument reports a value a write refused because it is outside what
	// the call admits: an attribute set that breaks its bounds, a reason that is
	// not one of the ReasonClass constants, a Verification that is none of the
	// forms it takes, a display name that is too long. Its text names the class
	// and never the value. Outwardly it is a 400 bad-request on an administration
	// route; a module that meets it in a value it wrote itself, the idp.*
	// attributes of a session payload, has found a defect of its own and answers
	// 503.
	ErrInvalidArgument = model.ErrInvalidArgument

	// ErrIdentifierRequired reports an account with no identifier that can serve as
	// a login name where a password is to be set. Outwardly it is a 409
	// login-identifier-required.
	ErrIdentifierRequired = errors.New("authn: the account has no identifier to log in with")

	// ErrUsernameImmutable reports a removal of a username, which stays with its
	// account for the account's whole life. Outwardly it is a 409
	// username-immutable. Deleting the account itself is not this refusal.
	ErrUsernameImmutable = errors.New("authn: a username cannot be removed or replaced")

	// ErrCleanupIncomplete reports that an account's creation or state, or a
	// service secret's state, is in force and an AccountLifecycle hook failed.
	// Repeating the same call finishes the cleanup. Outwardly it is a 503.
	ErrCleanupIncomplete = errors.New("authn: the state is in force and a cleanup hook failed")

	// ErrBindingConflict reports an external identity that another account holds.
	// Outwardly it is a 409.
	ErrBindingConflict = errors.New("authn: the external identity is bound to another account")

	// ErrLastLoginMethod reports an unlinking that would leave the account no way
	// to log in. Outwardly it is a 409.
	ErrLastLoginMethod = errors.New("authn: this is the account's last way to log in")

	// ErrLastTenantAdmin reports a membership removal a MembershipGuard refused
	// because it would leave the tenant with no tenant-administrator binding held
	// by a user account. Outwardly it is a 409.
	ErrLastTenantAdmin = errors.New("authn: the last tenant administrator binding held by a user account cannot be removed")

	// ErrAccountLastTenantAdmin reports an account deletion refused because the
	// account is the only tenant administrator held by a user account of an active
	// business tenant. Outwardly it is a 409 account-last-tenant-admin, a code of
	// its own rather than the generic conflict, so a surface can tell this
	// refusal from the other 409s and name the tenant the account still governs.
	// It is distinct from ErrLastTenantAdmin: that one is a membership removal's
	// refusal, this one is the account deletion's.
	ErrAccountLastTenantAdmin = errors.New("authn: the account is the last tenant administrator held by a user account in an organization")

	// ErrAccountOwnsOrganization reports an account deletion or suspension
	// refused because the account owns an active business organization.
	// Outwardly it is a 409 account-organization-owner, a code of its own so a
	// surface can tell this refusal from the other 409s and name the
	// organization the operator has to hand on or delete first. A personal
	// organization does not count: it follows the account and is ended with it.
	ErrAccountOwnsOrganization = errors.New("authn: the account owns an organization")

	// ErrCannotSuspendSelf reports a membership write that would suspend the
	// caller's own membership in the tenant. It keeps a tenant with at least one
	// active administrator: a tenant-administrator may not stop themselves from
	// governing it, while another administrator may. Outwardly it is a 409 with
	// the code authn.cannot_suspend_self, whose problem type is
	// urn:speed:authn:cannot-suspend-self; the member route maps it.
	ErrCannotSuspendSelf = errors.New("authn: an administrator cannot suspend their own membership")

	// ErrAccountUnavailable reports a disabled account on an external login path,
	// where the caller has already proved who they are at the provider, or a
	// password write whose transaction found the account no longer enabled, no
	// longer holding a credential, or no longer holding the identifier it named.
	// Outwardly it is a 403 account-unavailable, and on an anonymous password
	// reset a 403 password-reset-unavailable.
	ErrAccountUnavailable = errors.New("authn: the account is not available")

	// ErrLinkRequired reports a social login with no binding whose verified email
	// address matches an existing account, or an enterprise JIT sign-up that meets
	// an address already taken. Outwardly it is a 401 link-required.
	ErrLinkRequired = errors.New("authn: the external identity has to be linked to an existing account first")

	// ErrNotProvisioned reports an enterprise sign-in with no account an
	// administrator prepared. Outwardly it is a 401 login-failed, and the cause
	// goes to the log.
	ErrNotProvisioned = errors.New("authn: no account was provisioned for this identity")

	// ErrSignupClosed reports a first login at a provider while sign-up is closed,
	// or an anonymous password self-registration while its switch is not open.
	// Outwardly it is a 401 login-failed on a first login and a 403
	// signup-closed on the registration route, and the cause goes to the log.
	ErrSignupClosed = errors.New("authn: sign-up is closed")

	// ErrContactRequired reports an account that holds an unproved email address
	// being used for a capability that requires one. No method of the account
	// module returns it: a caller reads SignupVerification.SignupStateOf and
	// raises it itself. Outwardly it is a 403 contact-required.
	ErrContactRequired = errors.New("authn: the account has not verified an email address")

	// ErrPhoneRequired reports an account that holds no phone whose ownership it
	// proved being used for a capability that requires one, such as enrolling the
	// SMS second factor. No method of the account module returns it: a caller
	// raises it itself. Outwardly it is a 403 phone-required.
	ErrPhoneRequired = errors.New("authn: the account has not verified a phone number")

	// ErrDomainMismatch reports an enterprise sign-in whose email address is in a
	// domain the tenant has not verified. Outwardly it is a 401 login-failed, and
	// the cause goes to the log.
	ErrDomainMismatch = errors.New("authn: the email domain does not belong to the tenant")

	// ErrProvisionRefused is what a Provisioner returns to refuse a sign-up.
	// Outwardly it is a 401 login-failed, and the cause goes to the log.
	ErrProvisionRefused = errors.New("authn: the host refused to create the account")

	// ErrJITUsernameMissing reports a just-in-time login whose provider has a
	// claim strategy and whose assertion does not carry the configured claim.
	// Outwardly it is a 401 login-failed, and the cause goes to the log.
	ErrJITUsernameMissing = errors.New("authn: the provider's username claim is absent")

	// ErrJITUsernameInvalid reports a just-in-time login whose claim value does
	// not normalize to a username, or is one the system keeps for itself.
	// Outwardly it is a 401 login-failed, and the cause goes to the log.
	ErrJITUsernameInvalid = errors.New("authn: the provider's username claim is not a usable username")

	// ErrJITUsernameTaken reports a just-in-time login whose claim names a
	// username another account already holds. Outwardly it is a 401
	// login-failed, and the cause goes to the log.
	ErrJITUsernameTaken = errors.New("authn: the provider's username claim names a taken username")

	// ErrJITUsernameStrategy reports a just-in-time provider whose stored
	// username strategy is absent or one this build does not know. Outwardly it
	// is a 401 login-failed, and the cause goes to the log.
	ErrJITUsernameStrategy = errors.New("authn: the provider has no usable username strategy")

	// ErrUnavailable reports that an external dependency, the database, the
	// key-value store, a sender or an IdP, cannot be reached. The dependency's own
	// error is wrapped in it and goes to the log. Outwardly it is a 503 that does
	// not tell which. It is not a name for every runtime failure: a caller tells a
	// configuration defect, a refusal and a failing backend apart, because the
	// remedies differ.
	ErrUnavailable = errors.New("authn: a dependency is unavailable")

	// ErrHumanVerificationRequired reports a send that presented no
	// human-verification proof, or one that is invalid, expired or already used.
	// Outwardly it is a 403 with a problem code that names human verification,
	// which tells the client to obtain a fresh proof. It is distinct from
	// ErrUnavailable, the 503 of a verifier or of the store that keeps its tokens
	// when either cannot be reached, and from ErrHumanProofTooLong, the 400 of a
	// proof longer than the surface admits. No send happens under any of them.
	ErrHumanVerificationRequired = errors.New("authn: a valid human-verification proof is required")

	// ErrHumanProofTooLong reports a send whose human-verification proof is
	// longer than the surface admits. Outwardly it is a 400 bad-request, the
	// answer an oversized field always had, and no send happens. It is distinct
	// from ErrHumanVerificationRequired, which names a missing, invalid, expired
	// or already used proof, and from ErrInvalidArgument, which names an
	// unrelated value outside a call's domain.
	ErrHumanProofTooLong = errors.New("authn: the human-verification proof is too long")
)

// Failures of service accounts.
var (
	// ErrServiceAccountMembership reports a membership write aimed at a service
	// account, which holds exactly its one immutable membership. Outwardly it is
	// a 409 service-account-membership.
	ErrServiceAccountMembership = errors.New("authn: a service account's membership cannot be written")

	// ErrSecretEscalation reports a secret issuance whose target holds a
	// permission the issuer does not hold, or one with no ServiceSecretPolicy
	// assembled. Outwardly it is a 403 secret-escalation.
	ErrSecretEscalation = errors.New("authn: the issuer does not cover the service account's permissions")

	// ErrSecretExpiryRequired reports a secret issuance that named no expiry
	// while a maximum lifetime is configured. Outwardly it is a 400
	// secret-expiry-required.
	ErrSecretExpiryRequired = errors.New("authn: a service secret needs an expiry")

	// ErrSecretExpiryTooLong reports a secret issuance whose expiry lies beyond
	// the configured maximum lifetime. Outwardly it is a 400 secret-expiry-too-long.
	ErrSecretExpiryTooLong = errors.New("authn: the service secret's expiry is beyond the maximum lifetime")

	// ErrSecretNotFound reports a service secret that does not exist or does not
	// belong to the named account. A route answers it with an empty 404.
	ErrSecretNotFound = errors.New("authn: the service secret was not found")
)

// Failures of sessions, flows and second factors.
var (
	// ErrSessionNotFound reports a session that does not exist, as Sessions.Get
	// and Status say it. The gateway turns it into a 401 and the cause goes to the
	// log.
	ErrSessionNotFound = errors.New("authn: session not found")

	// ErrSessionRevoked reports that Sessions.ForCredential met a revoked service
	// session. The token is not exchanged, and the token endpoint states the
	// failure in its own terms.
	ErrSessionRevoked = errors.New("authn: session was revoked")

	// ErrCSRF reports a cross-origin check that failed. The gateway turns it into
	// a 401 and the cause goes to the log.
	ErrCSRF = errors.New("authn: cross-origin check failed")

	// ErrFlowInvalid reports a login flow that is expired, used, bound to someone
	// else, or consumed by a concurrent call. Outwardly it is a 401 flow-invalid.
	ErrFlowInvalid = errors.New("authn: the flow is not valid")

	// ErrStepOutOfOrder reports an answer that does not belong to the flow's
	// current step. Outwardly it is a 401 flow-invalid.
	ErrStepOutOfOrder = errors.New("authn: the answer is out of order")

	// ErrMethodDisabled reports a login method that disabled-methods has turned
	// off. Outwardly it is a 403 method-disabled.
	ErrMethodDisabled = errors.New("authn: the login method is disabled")

	// ErrFactorLimit reports a kind of factor at its per-kind maximum. Outwardly it
	// is a 409 conflict.
	ErrFactorLimit = errors.New("authn: the account has the most factors of this kind it may")

	// ErrLastFactor reports the removal of the last factor of an account that
	// requires one. Outwardly it is a 409 conflict.
	ErrLastFactor = errors.New("authn: this is the account's last factor")

	// ErrFactorNotEnrolled reports a factor that is not registered, or one still
	// pending that was used to verify. Outwardly it is merged into login-failed.
	ErrFactorNotEnrolled = errors.New("authn: the factor is not enrolled")

	// ErrReplay reports a TOTP counter or a WebAuthn signature count that replays.
	// Outwardly it is merged into login-failed.
	ErrReplay = errors.New("authn: replay of a one-time value")

	// ErrFactorFlagged reports a factor whose credential is suspected of being a
	// clone: the assertion is refused, the multi-factor module disables the factor
	// and announces the change as flagged. Outwardly it is merged into login-failed.
	ErrFactorFlagged = errors.New("authn: the factor's credential was flagged as a possible clone")

	// ErrStepUpRequired reports an assurance level, a freshness, a local-only
	// requirement or a method set that the identity does not meet. Outwardly it is
	// a 401 insufficient_user_authentication.
	ErrStepUpRequired = errors.New("authn: a stronger or fresher authentication is required")

	// ErrFactorNotSeasoned reports an actor with no enabled non-SMS factor that
	// has been active for sensitive-min-age, on the highest-privilege actions that
	// require one. Re-authenticating cannot satisfy it, so it is not a step-up.
	// Outwardly it is a 403 factor-not-seasoned.
	ErrFactorNotSeasoned = errors.New("authn: the account has no seasoned non-SMS factor")

	// ErrForbidden reports that a Decider refused, or that none is there.
	// Outwardly it is a 403 forbidden.
	ErrForbidden = errors.New("authn: the action is not allowed")

	// ErrAuditRequired reports that the mandatory audit row of an action could not
	// be written, so the action was not carried out. Outwardly it is a 503.
	ErrAuditRequired = errors.New("authn: the audit row of the action could not be written")
)

// Failures of tokens.
var (
	// ErrTokenInvalid reports an access token that is not valid. The gateway
	// turns it into a 401 and the cause goes to the log.
	ErrTokenInvalid = errors.New("authn: the access token is not valid")

	// ErrWorkloadRejected reports that an exchange is refused: the host's
	// WorkloadResolver refused the identity token, or the account the resolver
	// named is not an enabled service account. The token endpoint answers
	// invalid_request.
	ErrWorkloadRejected = errors.New("authn: the host rejected the workload")

	// ErrInvalidGrant reports a refresh token that is not valid or already used,
	// and a session of a kind that has no refresh token. At the token endpoint it
	// is invalid_grant.
	ErrInvalidGrant = errors.New("authn: the grant is not valid")

	// ErrInvalidTarget reports a resource that is not an address within the
	// audience. The token endpoint answers 400 invalid_target.
	ErrInvalidTarget = errors.New("authn: the resource is not an address within the audience")

	// ErrClientUnknown reports an authorize request whose client is not
	// registered or whose metadata document does not hold.
	ErrClientUnknown = errors.New("authn: the client is not registered or its metadata document does not hold")

	// ErrRedirectMismatch reports an authorize request whose redirect URI is not
	// one of the client's.
	ErrRedirectMismatch = errors.New("authn: the redirect URI is not one of the client's")

	// ErrAuthorizeRequestInvalid reports a consent call that reads no pending
	// authorization request: it expired, was decided, or does not exist.
	ErrAuthorizeRequestInvalid = errors.New("authn: the authorization request is unknown, expired or decided")

	// ErrBrowserSessionRequired reports a consent call whose identity is not a
	// browser session.
	ErrBrowserSessionRequired = errors.New("authn: the call needs a browser session")

	// ErrBoundTenantInvalid reports a tenant chosen at approval that cannot bind
	// the token: it does not resolve, no directory is there, or the account is
	// not an effective member. The three are not told apart.
	ErrBoundTenantInvalid = errors.New("authn: the tenant cannot bind the token")

	// ErrRefreshReuse reports that a refresh token which was already used was
	// presented past the grace: the whole family of the session has been revoked.
	// At the token endpoint it is invalid_grant.
	ErrRefreshReuse = errors.New("authn: a used refresh token was presented again")

	// ErrNoSigningKey reports an issue with no signing key configured. A caller on
	// the issuing path answers 503.
	ErrNoSigningKey = errors.New("authn: no signing key is configured")

	// ErrReservedClaim reports a ClaimsContributor that returned a reserved claim
	// name. The issue fails as a whole. It is a defect in the host's
	// implementation.
	ErrReservedClaim = errors.New("authn: a claims contributor returned a reserved claim")
)

// Failures of impersonation.
var (
	// ErrImpersonationRestricted reports a start that breaks a restriction on the
	// impersonator, the target or the parameters, without saying which, and a
	// route of this capability refused while an impersonation is on. Outwardly it
	// is a 403 impersonation-restricted.
	ErrImpersonationRestricted = errors.New("authn: the impersonation is restricted")

	// ErrImpersonationActive reports a session that already has an unended valid
	// record. Outwardly it is a 409.
	ErrImpersonationActive = errors.New("authn: an impersonation is already active on this session")

	// ErrNotImpersonating reports an end with no unended record on the session, a
	// revoke of a record that does not exist, a query on a session with no valid
	// record, and an access token asked for a record that is not active. On the
	// management routes it is outwardly a 404.
	ErrNotImpersonating = errors.New("authn: there is no impersonation")

	// ErrImpersonationNeedsSession reports a caller with no session to bind to.
	// Outwardly it is a 403 impersonation-restricted, the same as
	// ErrImpersonationRestricted.
	ErrImpersonationNeedsSession = errors.New("authn: the impersonation needs a session to bind to")
)

// Failures of SMS and of enterprise SSO.
var (
	// ErrUnsupportedRegion reports a phone number whose prefix is not in the
	// allowed table. Outwardly it is a 400 unsupported-region.
	ErrUnsupportedRegion = errors.New("authn: the phone number's region is not supported")

	// ErrDomainClaimed reports an email domain that another IdP has verified.
	// Outwardly it is a 409.
	ErrDomainClaimed = errors.New("authn: the domain is verified for another identity provider")

	// ErrProviderNotFound reports an identity provider that does not exist, as
	// SSOProviders.Get, Secret and Tenant say it. The management routes turn it
	// into a 404. It names a class and no identifier.
	ErrProviderNotFound = errors.New("authn: the identity provider was not found")

	// ErrDomainClaimNotFound reports an identity provider that holds no claim
	// on an email domain, as SSOProviders.VerifyDomain says it for a missing
	// claim, a released provider's claim and a domain that does not normalize.
	// The management routes turn it into a 404. It names a class and no domain.
	ErrDomainClaimNotFound = errors.New("authn: the provider holds no claim on the domain")

	// ErrDomainVerificationFailed reports a TXT lookup that resolved without a
	// record holding speed-authn=<token>, as SSOProviders.VerifyDomain says it.
	// The claim stays unverified. The management routes turn it into a 409.
	ErrDomainVerificationFailed = errors.New("authn: the domain's TXT records do not hold the verification token")

	// ErrAssertionReplay reports a SAML assertion identifier that was seen
	// already. The login fails, and a Warn and a metric record it.
	ErrAssertionReplay = errors.New("authn: the assertion was already used")
)

// LinkRequiredError is ErrLinkRequired with the address whose existing account
// refused the login. It changes no answer: errors.Is on ErrLinkRequired still
// holds for it. The address is what lets a surface name the collision to the
// caller the provider proved owns the address. Error returns the sentinel's
// text and carries no address, because errors reach logs.
type LinkRequiredError struct {
	// Email is the external identity's verified address, the one an existing
	// account already holds.
	Email string
}

// Error returns the sentinel's text, so an error that reaches a log names no
// address.
func (e *LinkRequiredError) Error() string { return ErrLinkRequired.Error() }

// Unwrap returns ErrLinkRequired, so errors.Is holds for the refusal.
func (e *LinkRequiredError) Unwrap() error { return ErrLinkRequired }

// AccountLastTenantAdminError is ErrAccountLastTenantAdmin with the tenant the
// account still administers. It changes no answer: errors.Is on
// ErrAccountLastTenantAdmin still holds for it. The identifier is what lets a
// surface name the organization an operator has to hand to another
// administrator before the account can be deleted. Error returns the
// sentinel's text and carries no identifier, because errors reach logs.
type AccountLastTenantAdminError struct {
	// Tenant is the identifier of the active business tenant whose only
	// tenant-administrator binding names the account.
	Tenant string
}

// Error returns the sentinel's text, so an error that reaches a log names no
// tenant.
func (e *AccountLastTenantAdminError) Error() string { return ErrAccountLastTenantAdmin.Error() }

// Unwrap returns ErrAccountLastTenantAdmin, so errors.Is holds for the refusal.
func (e *AccountLastTenantAdminError) Unwrap() error { return ErrAccountLastTenantAdmin }

// AccountOwnsOrganizationError is ErrAccountOwnsOrganization with the
// organization the account owns. It changes no answer: errors.Is on
// ErrAccountOwnsOrganization still holds for it. The identifier is what lets a
// surface name the organization an operator has to hand on or delete before the
// account can be deleted or suspended. Error returns the sentinel's text and
// carries no identifier, because errors reach logs.
type AccountOwnsOrganizationError struct {
	// Tenant is the identifier of the active business tenant the account owns.
	Tenant string
}

// Error returns the sentinel's text, so an error that reaches a log names no
// tenant.
func (e *AccountOwnsOrganizationError) Error() string { return ErrAccountOwnsOrganization.Error() }

// Unwrap returns ErrAccountOwnsOrganization, so errors.Is holds for the
// refusal.
func (e *AccountOwnsOrganizationError) Unwrap() error { return ErrAccountOwnsOrganization }
