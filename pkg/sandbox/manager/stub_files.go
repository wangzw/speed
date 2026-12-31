package manager

import (
	"context"
	"errors"
)

// RemoveFile implements sandbox.Sandboxes. It is not supported yet: it reads no
// row and calls no supervisor.
func (m *manager) RemoveFile(ctx context.Context, _, _ string) (err error) {
	defer func() { m.recordOperation(ctx, "RemoveFile", err) }()

	return errors.New("sandbox.manager: RemoveFile is not supported yet")
}
