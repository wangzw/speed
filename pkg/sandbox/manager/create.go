package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Create(context.Context, sandbox.Declaration) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{}, errNotImplemented
}
