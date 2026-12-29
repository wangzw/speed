package manager

import (
	"context"

	"github.com/vislake/speed/pkg/sandbox"
)

type stubRefresher struct{}

func newCommandRefresher(*manager) commandRefresher { return stubRefresher{} }

func (stubRefresher) refresh(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
	return nil, errNotImplemented
}

type stubCaller struct{}

func newSupervisorCaller(*manager) supervisorCaller { return stubCaller{} }

func (stubCaller) call(context.Context, sandboxRow, supervisorCall) error { return errNotImplemented }

func (m *manager) Run(context.Context, string, sandbox.CommandSpec) (sandbox.Command, error) {
	return sandbox.Command{}, errNotImplemented
}

func (m *manager) Command(context.Context, string) (sandbox.Command, error) {
	return sandbox.Command{}, errNotImplemented
}

func (m *manager) Commands(context.Context, string, sandbox.CommandQuery) ([]sandbox.Command, error) {
	return nil, errNotImplemented
}

func (m *manager) Cancel(context.Context, string) error { return errNotImplemented }

func (m *manager) Resize(context.Context, string, sandbox.TerminalSize) error {
	return errNotImplemented
}

func (m *manager) DiscardOutput(context.Context, string) error { return errNotImplemented }
