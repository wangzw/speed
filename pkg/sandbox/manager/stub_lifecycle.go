package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) Create(context.Context, sandbox.Declaration) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{}, errNotImplemented
}

func (m *manager) Get(context.Context, string) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{}, errNotImplemented
}

func (m *manager) List(context.Context, sandbox.ListQuery) ([]sandbox.Sandbox, error) {
	return nil, errNotImplemented
}

func (m *manager) Suspend(context.Context, string, sandbox.SuspendOptions) error {
	return errNotImplemented
}

func (m *manager) Resume(context.Context, string) error { return errNotImplemented }
