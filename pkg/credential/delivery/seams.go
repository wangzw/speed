package delivery

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// errLeaseLost is what heldLease.check answers when the lease is no longer the
// holder's own; a write inside the lease gives up on it. It is an internal
// error and wraps no sentinel.
var errLeaseLost = errors.New("credential.delivery: the environment lease is no longer held")

// A seam implementation reaches the other seams and the dependencies through
// the deliverer when it is called, never when it is built, so a test double
// swapped in after construction takes effect.

// tunables reads the runtime settings. A read that fails or is out of its
// domain takes the declared default and logs an Error.
type tunables interface {
	convergeInterval(ctx context.Context) time.Duration
	leaseDuration(ctx context.Context) time.Duration
	helperRetry(ctx context.Context) time.Duration
	livenessInterval(ctx context.Context) time.Duration
	writeTimeout(ctx context.Context) time.Duration
}

// carriers is the table of the carriers the assembly provides, by kind.
type carriers interface {
	// carrier returns the carrier of that kind.
	carrier(kind string) (Carrier, bool)
	// list returns every carrier ordered by kind.
	list() []Carrier
}

// converger is the only entry of convergence. The tenant comes from ctx.
type converger interface {
	// converge brings env's deliveries in line with its plan under the
	// environment lease. fg is true for a caller, which waits for the lease,
	// and false for a background round, which skips an environment whose lease
	// it cannot take.
	converge(ctx context.Context, env Environment, fg bool) error
}

// leaser takes the lease of one environment. The tenant comes from ctx.
type leaser interface {
	// acquire takes the lease of env by replacing the lease its plan row holds,
	// once that has expired, with a random token of this call; the new expiry
	// is the database clock plus lease-duration. With fg true it waits until
	// the lease is taken or ctx ends; with fg false a lease it cannot take
	// returns (nil, nil). It answers an error wrapping ErrNotFound when the
	// plan row does not exist: inserting the row is the caller's business.
	acquire(ctx context.Context, env Environment, fg bool) (heldLease, error)
}

// heldLease is a lease that was taken. While it is held it is renewed every
// quarter of its duration, and a renewal that fails loses it.
type heldLease interface {
	// leaseContext ends when the lease is lost or released.
	leaseContext() context.Context
	// check locks the plan row in tx and verifies that the lease token is still
	// this lease's, otherwise it answers errLeaseLost.
	check(tx *gorm.DB) error
	// release stops the renewals and clears the lease if its token is still
	// this lease's. It may be called again.
	release(ctx context.Context) error
}

// holderQueue holds the environments waiting for a background convergence,
// one entry per environment.
type holderQueue interface {
	// push queues env of tenant and does not block.
	push(tenant string, env Environment)
	// drain takes the queued environments one by one and converges each in
	// the background way, and returns when the queue is empty. It is the body
	// of the queue loop.
	drain(ctx context.Context) error
}

// agentAnswerer answers one call under the ssh-agent convention. The caller
// has found helper in the plan of env, and helper.Protocol is ssh-agent.
type agentAnswerer interface {
	// answerAgent answers r. withdrawn is true when env has been withdrawn: the
	// answer is then a failure.
	answerAgent(ctx context.Context, env Environment, helper HelperTarget, withdrawn bool, r HelperRequest) (HelperReply, error)
}

// answerAudit writes the audit row of one answer.
type answerAudit interface {
	record(ctx context.Context, env Environment, a answerRecord)
}

// answerRecord is what the audit row of an answer says.
type answerRecord struct {
	// Path is the Path of the helper item.
	Path     string
	Protocol string
	// Aliases are the aliases the answer used.
	Aliases []string
	// Host is the host of the request after normalisation; empty when the
	// request names none.
	Host   string
	Result answerResult
	// Reason says why the credential could not be given: the reasons of the
	// failing aliases, each once, sorted and joined by commas. Empty when the
	// answer gives none.
	Reason string
}

// answerResult is how an answer ended.
type answerResult string

const (
	// answerGiven means the answer carries a value.
	answerGiven answerResult = "given"
	// answerNone means there was no credential to give.
	answerNone answerResult = "none"
	// answerUnavailable means the credential could not be given.
	answerUnavailable answerResult = "unavailable"
)

// config is the decoded and validated configuration; it does not change after
// Init.
type config struct {
	// helpers maps an architecture, spelled as GOARCH, to the contents of the
	// helper program built for it.
	helpers map[string][]byte
	// helperDigests maps an architecture to the SHA-256 of its helper program,
	// in hexadecimal.
	helperDigests map[string]string
}
