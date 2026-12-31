package manager

import (
	"context"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

type stubChanges struct{}

func newChanges(*manager) changes { return stubChanges{} }

func (stubChanges) bump(*gorm.DB, string, []credential.Holder) error { return errNotImplemented }

func (stubChanges) stage(*gorm.DB, event.Event) error { return errNotImplemented }

func (stubChanges) afterCommit(tx *gorm.DB, fn func()) error { return registerCommitAction(tx, fn) }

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
