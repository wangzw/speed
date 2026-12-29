package manager

import "context"

type stubCaller struct{}

func newSupervisorCaller(*manager) supervisorCaller { return stubCaller{} }

func (stubCaller) call(context.Context, sandboxRow, supervisorCall) error { return errNotImplemented }
