package manager

import (
	"context"
	"io"
)

func (m *manager) WriteInput(context.Context, string, io.Reader, bool) (int64, error) {
	return 0, errNotImplemented
}
