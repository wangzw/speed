package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Command(context.Context, string) (sandbox.Command, error) {
	return sandbox.Command{}, errNotImplemented
}

func (m *manager) Commands(context.Context, string, sandbox.CommandQuery) ([]sandbox.Command, error) {
	return nil, errNotImplemented
}
