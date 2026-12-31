package manager

import (
	"context"

	"github.com/vislake/speed/pkg/credential"
)

type stubDeleter struct{}

func newDeleter(*manager) deleter { return stubDeleter{} }

func (stubDeleter) deleteCredential(context.Context, string, string, deleteMode) error {
	return errNotImplemented
}

func (m *manager) Delete(context.Context, string, credential.DeleteOptions) error {
	return errNotImplemented
}
