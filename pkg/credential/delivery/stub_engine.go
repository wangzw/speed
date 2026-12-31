package delivery

import "context"

type stubConverger struct{}

func newConverger(*deliverer) converger { return stubConverger{} }

func (stubConverger) converge(context.Context, Environment, bool) error { return errNotImplemented }

func (*deliverer) Sync(context.Context, Environment) error { return errNotImplemented }
