package manager

import (
	"context"

	"github.com/vislake/speed/pkg/credential"
)

func (m *manager) Release(context.Context, credential.Holder) error { return errNotImplemented }

func (m *manager) Sequences(context.Context, string, credential.Cursor, int) ([]credential.HolderSequence, credential.Cursor, error) {
	return nil, "", errNotImplemented
}
