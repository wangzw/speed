package credential

import "errors"

// The sentinels of this capability. Callers match them with errors.Is.
var (
	// ErrNotFound means the credential, holder, alias or authorization
	// session does not exist.
	ErrNotFound = errors.New("credential: not found")
	// ErrInvalidUse means a use declaration is invalid.
	ErrInvalidUse = errors.New("credential: invalid use")
	// ErrInvalidSpec means a credential declaration or authorization request
	// is invalid.
	ErrInvalidSpec = errors.New("credential: invalid spec")
	// ErrNameTaken means the owner already has a credential of this name.
	ErrNameTaken = errors.New("credential: name taken")
	// ErrIDTaken means the given ID is still referenced by a credential row, a
	// reclaim row or a use. The caller waits for the holder to release it or
	// picks another ID. The error also satisfies ErrInvalidSpec, so callers
	// that match only ErrInvalidSpec keep working; a caller that tells the two
	// apart tests ErrIDTaken first.
	ErrIDTaken = errors.New("credential: id taken")
	// ErrUnknownKind means the kind is not declared by an enabled module.
	ErrUnknownKind = errors.New("credential: unknown kind")
	// ErrNotPermitted means a user-owned credential may not be used this way.
	ErrNotPermitted = errors.New("credential: not permitted")
	// ErrUnavailable means no value can be given now: the credential cannot be
	// handed out, is invalid with an expired value, or is being deleted.
	ErrUnavailable = errors.New("credential: unavailable")
	// ErrInUse means holders still use the credential.
	ErrInUse = errors.New("credential: in use")
	// ErrQuotaExceeded means the number of credentials is at its limit.
	ErrQuotaExceeded = errors.New("credential: quota exceeded")
	// ErrAccountChange means reauthorization produced a different account, or
	// an account that cannot be read.
	ErrAccountChange = errors.New("credential: account change")
	// ErrUnsupported means the assembly lacks a feature this call needs.
	ErrUnsupported = errors.New("credential: unsupported")
	// ErrPending means a device authorization has not completed, or another
	// call is completing the session.
	ErrPending = errors.New("credential: pending")
	// ErrAuthFailed means the authorization has failed.
	ErrAuthFailed = errors.New("credential: authorization failed")
	// ErrUpstream means the third party is unreachable or temporarily
	// refusing.
	ErrUpstream = errors.New("credential: upstream")
	// ErrAddressNotAllowed means a provider address is a private address that
	// has not been allowed.
	ErrAddressNotAllowed = errors.New("credential: address not allowed")

	// ErrUnknownKey means the signing credential has no such key.
	ErrUnknownKey = errors.New("credential: unknown key")

	// ErrRejected is returned by a Renewer: the third party plainly rejects
	// the original.
	ErrRejected = errors.New("credential: rejected")
	// ErrBadParams is returned by a Renewer: the third party plainly rejects
	// the params of this use.
	ErrBadParams = errors.New("credential: bad params")
)
