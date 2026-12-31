package local

import (
	"context"
	"errors"
)

// HelperChannel is not implemented yet.
func (c *carrier) HelperChannel(context.Context, string) ([]byte, error) {
	return nil, errors.New("credential.local: HelperChannel is not implemented")
}
