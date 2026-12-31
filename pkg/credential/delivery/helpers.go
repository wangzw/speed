package delivery

import "context"

// Helpers answers the calls of the helper programs, relayed by the carrier
// that hosts them. The carrier supplies the tenant in ctx and env; neither is
// taken from the call's content.
type Helpers interface {
	// Answer answers one call of the helper item at r.Path in env's plan.
	Answer(ctx context.Context, env Environment, r HelperRequest) (HelperReply, error)
}

// HelperRequest is one call of a helper program.
type HelperRequest struct {
	// Path is the helper item's path in the plan, read from the helper's
	// configuration file rather than from the name it was run by.
	Path string
	// Args are the arguments the tool gave the helper.
	Args []string
	// Stdin is what the tool wrote to the helper's standard input; under
	// ssh-agent, one agent message without its length prefix.
	Stdin []byte
	// HostKey is the server host key reported on this connection under
	// ssh-agent; nil when there is none.
	HostKey []byte
}

// HelperReply is what the helper writes and exits with. Under ssh-agent,
// Stdout is one agent reply without its length prefix and ExitCode is zero.
type HelperReply struct {
	Stdout   []byte
	ExitCode int
}
