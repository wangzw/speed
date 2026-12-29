package manager

import "context"

type stubDestroyer struct{}

func newDestroyer(*manager) destroyer { return stubDestroyer{} }

func (stubDestroyer) destroy(context.Context, sandboxRef) error { return errNotImplemented }

func (m *manager) Destroy(context.Context, string) error { return errNotImplemented }
