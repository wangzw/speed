package local

import (
	"context"
	"errors"
)

// Open is not implemented yet.
func (c *carrier) Open(context.Context, string, LocalSpec) error {
	return errors.New("credential.local: Open is not implemented")
}

// Close is not implemented yet.
func (c *carrier) Close(context.Context, string) error {
	return errors.New("credential.local: Close is not implemented")
}
