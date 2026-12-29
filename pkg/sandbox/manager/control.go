package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Cancel(context.Context, string) error { return errNotImplemented }

func (m *manager) Resize(context.Context, string, sandbox.TerminalSize) error {
	return errNotImplemented
}

func (m *manager) DiscardOutput(context.Context, string) error { return errNotImplemented }
