package sandbox

import (
	"bytes"
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	sbx "github.com/vislake/speed/pkg/sandbox"
)

var _ sbx.CallHandler = (*product)(nil)

// Service returns the service name the helper program calls.
func (p *product) Service() string { return serviceName }

// HandleCall answers one helper request from the sandbox sandboxID. The request
// is untrusted: the environment the helper is answered for comes from sandboxID
// and ctx alone. While the module is stopping it answers a reply that tells the
// helper to treat the channel as unreachable.
func (p *product) HandleCall(ctx context.Context, sandboxID string, request []byte) ([]byte, error) {
	if p.stopping.Load() {
		return handlerEncodeReply(helperwire.Reply{Retry: true})
	}
	req, err := helperwire.DecodeRequest(bytes.NewReader(request))
	if err != nil {
		// The cause is left out: it may quote a character of the request.
		return nil, fmt.Errorf("credential.sandbox: sandbox %q: the helper request of %d bytes is not valid: %w",
			sandboxID, len(request), helperwire.ErrMalformed)
	}
	reply, err := p.helpers.Answer(ctx, delivery.Environment{Kind: Kind, ID: sandboxID}, delivery.HelperRequest{
		Path:    req.Path,
		Args:    req.Args,
		Stdin:   req.Stdin,
		HostKey: req.HostKey,
	})
	if err != nil {
		return nil, fmt.Errorf("credential.sandbox: sandbox %q: answering the helper request: %w", sandboxID, err)
	}
	return handlerEncodeReply(helperwire.Reply{Stdout: reply.Stdout, ExitCode: reply.ExitCode})
}

// handlerEncodeReply encodes r in the form the helper program reads back.
func handlerEncodeReply(r helperwire.Reply) ([]byte, error) {
	var buf bytes.Buffer
	if err := helperwire.EncodeReply(&buf, r); err != nil {
		return nil, fmt.Errorf("credential.sandbox: encoding the helper reply: %w", err)
	}
	return buf.Bytes(), nil
}
