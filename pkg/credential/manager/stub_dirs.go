package manager

import "context"

type stubDirStore struct{}

func newDirStore(*manager) dirStore { return stubDirStore{} }

func (stubDirStore) create(context.Context, string, string) error { return errNotImplemented }

func (stubDirStore) ensure(context.Context, string, string) (string, error) {
	return "", errNotImplemented
}

func (stubDirStore) clear(context.Context, string, string) error { return errNotImplemented }

func (stubDirStore) remove(context.Context, string, string) error { return errNotImplemented }

func (stubDirStore) refresh(context.Context, credentialRow, renewMode) error {
	return errNotImplemented
}

func (stubDirStore) rootMounted(context.Context) bool { return false }

func (m *manager) scanRound(context.Context) error { return errNotImplemented }
