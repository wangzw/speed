package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Run(context.Context, string, sandbox.CommandSpec) (sandbox.Command, error) {
	return sandbox.Command{}, errNotImplemented
}
