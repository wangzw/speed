package manager

import (
	"context"
	"io"

	"github.com/vislake/speed/pkg/sandbox"
)

func (m *manager) WriteInput(context.Context, string, io.Reader, bool) (int64, error) {
	return 0, errNotImplemented
}

func (m *manager) Output(context.Context, string, sandbox.OutputQuery) (sandbox.OutputReader, error) {
	return nil, errNotImplemented
}

func (m *manager) WriteFile(context.Context, string, string, io.Reader, int64) error {
	return errNotImplemented
}

func (m *manager) ReadFile(context.Context, string, string) (io.ReadCloser, error) {
	return nil, errNotImplemented
}
