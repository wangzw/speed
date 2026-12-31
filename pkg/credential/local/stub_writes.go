package local

import (
	"context"
	"errors"
	"io/fs"

	"github.com/vislake/speed/pkg/credential"
)

// WriteFile is not implemented yet.
func (c *carrier) WriteFile(context.Context, string, string, fs.FileMode, []byte) error {
	return errors.New("credential.local: WriteFile is not implemented")
}

// RemoveFile is not implemented yet.
func (c *carrier) RemoveFile(context.Context, string, string) error {
	return errors.New("credential.local: RemoveFile is not implemented")
}

// PlaceDir is not implemented yet.
func (c *carrier) PlaceDir(context.Context, string, credential.DirRef, string) error {
	return errors.New("credential.local: PlaceDir is not implemented")
}

// UnplaceDir is not implemented yet.
func (c *carrier) UnplaceDir(context.Context, string, string) error {
	return errors.New("credential.local: UnplaceDir is not implemented")
}
