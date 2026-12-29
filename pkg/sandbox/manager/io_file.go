package manager

import (
	"context"
	"io"
)

func (m *manager) WriteFile(context.Context, string, string, io.Reader, int64) error {
	return errNotImplemented
}

func (m *manager) ReadFile(context.Context, string, string) (io.ReadCloser, error) {
	return nil, errNotImplemented
}
