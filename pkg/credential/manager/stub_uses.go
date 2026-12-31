package manager

import (
	"context"

	"github.com/vislake/speed/pkg/credential"
)

func (m *manager) Preview(context.Context, credential.HoldOptions, map[string]credential.Use) (map[string]credential.DirRef, error) {
	return nil, errNotImplemented
}

func (m *manager) Hold(context.Context, credential.Holder, credential.HoldOptions, map[string]credential.Use) error {
	return errNotImplemented
}

func (m *manager) Value(context.Context, credential.Holder, string) (credential.Value, error) {
	return credential.Value{}, errNotImplemented
}

func (m *manager) Refresh(context.Context, credential.Holder) error { return errNotImplemented }

func (m *manager) Snapshot(context.Context, credential.Holder) (credential.Snapshot, error) {
	return credential.Snapshot{}, errNotImplemented
}

func (m *manager) Directory(context.Context, credential.Holder, string) (credential.DirRef, error) {
	return credential.DirRef{}, errNotImplemented
}

func (m *manager) Release(context.Context, credential.Holder) error { return errNotImplemented }

func (m *manager) Sequences(context.Context, string, credential.Cursor, int) ([]credential.HolderSequence, credential.Cursor, error) {
	return nil, "", errNotImplemented
}
