package sandbox

import (
	"errors"
	"fmt"

	"github.com/vislake/speed/pkg/credential/delivery"
	sbx "github.com/vislake/speed/pkg/sandbox"
)

// carrierClassify maps err, which a Sandboxes method answered for operation op
// on sandbox id, to the delivery sentinel the Carrier contract names for it:
// ErrStateConflict to ErrNotRunning, ErrSandboxBusy and ErrRuntimeUnavailable
// to ErrBusy, ErrSandboxNotFound to ErrGone. The answer wraps both the sentinel
// and err. Any other error is wrapped with op and id only, and wraps no
// delivery sentinel; in particular it is never ErrGone.
func carrierClassify(op, id string, err error) error {
	if err == nil {
		return nil
	}
	var class error
	switch {
	case errors.Is(err, sbx.ErrStateConflict):
		class = delivery.ErrNotRunning
	case errors.Is(err, sbx.ErrSandboxBusy), errors.Is(err, sbx.ErrRuntimeUnavailable):
		class = delivery.ErrBusy
	case errors.Is(err, sbx.ErrSandboxNotFound):
		class = delivery.ErrGone
	default:
		return fmt.Errorf("credential.sandbox: %s sandbox %q: %w", op, id, err)
	}
	return fmt.Errorf("credential.sandbox: %s sandbox %q: %w: %w", op, id, class, err)
}
