package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Output(context.Context, string, sandbox.OutputQuery) (sandbox.OutputReader, error) {
	return nil, errNotImplemented
}
