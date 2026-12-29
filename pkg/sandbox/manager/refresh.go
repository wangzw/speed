package manager

import "context"

type stubRefresher struct{}

func newCommandRefresher(*manager) commandRefresher { return stubRefresher{} }

func (stubRefresher) refresh(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
	return nil, errNotImplemented
}
