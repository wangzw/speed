package delivery

import "context"

func (*deliverer) Env(context.Context, Environment) (EnvResult, error) {
	return EnvResult{}, errNotImplemented
}

func (*deliverer) Status(context.Context, Environment) (PlanStatus, error) {
	return PlanStatus{}, errNotImplemented
}

func (*deliverer) Withdraw(context.Context, Environment) error { return errNotImplemented }

func (*deliverer) Forget(context.Context, Environment) error { return errNotImplemented }
