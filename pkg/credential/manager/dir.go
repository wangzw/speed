package manager

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
)

// dirPerm is the permission of every directory the package creates for a
// directory credential.
const dirPerm fs.FileMode = 0o700

// dirHandle is the credential.Dir of one credential directory. Its errors name
// paths relative to the directory only. It is safe for concurrent use, and
// once its close function has run every method answers an error wrapping
// fs.ErrClosed.
type dirHandle struct {
	root *nofollow.Root
}

var _ credential.Dir = (*dirHandle)(nil)

// openDir opens the credential directory at path, its location on the host,
// and returns the handle with the function that closes it. The error names the
// directory as "." and never carries path; it satisfies errors.Is with
// fs.ErrNotExist for a missing directory and with credential.ErrUnsupported on
// a platform without nofollow.
func openDir(path string) (*dirHandle, func() error, error) {
	root, err := nofollow.Open(path)
	if err != nil {
		if pe, ok := errors.AsType[*fs.PathError](err); ok {
			err = &fs.PathError{Op: pe.Op, Path: ".", Err: pe.Err}
		}
		return nil, nil, dirError(err)
	}
	return &dirHandle{root: root}, func() error { return dirError(root.Close()) }, nil
}

// dirError returns err, made to satisfy errors.Is with credential.ErrUnsupported
// as well when it reports a platform nofollow does not support.
func dirError(err error) error {
	if errors.Is(err, nofollow.ErrUnsupported) {
		return fmt.Errorf("%w: %w", credential.ErrUnsupported, err)
	}
	return err
}

// List returns the regular files below the directory in lexical order; each
// Name is the slash-separated path relative to the directory.
func (d *dirHandle) List() ([]fs.FileInfo, error) {
	files, _, err := d.listCounted()
	return files, err
}

// listCounted is List that also returns how many entries it passed over:
// symbolic links, pipes, sockets, devices and directories replaced meanwhile.
func (d *dirHandle) listCounted() ([]fs.FileInfo, int, error) {
	var files []fs.FileInfo
	skipped, err := d.root.Walk(func(_ string, info fs.FileInfo) error {
		files = append(files, info)
		return nil
	})
	if err != nil {
		return nil, skipped, dirError(err)
	}
	return files, skipped, nil
}

// ReadFile returns the content of the regular file name, failing without
// reading it when it is larger than limit bytes.
func (d *dirHandle) ReadFile(name string, limit int64) ([]byte, error) {
	data, err := d.root.ReadFile(name, limit)
	return data, dirError(err)
}

// WriteFile replaces the regular file name with data and permissions
// mode.Perm() by renaming a temporary file of the same directory into place;
// a failure leaves no temporary file.
func (d *dirHandle) WriteFile(name string, mode fs.FileMode, data []byte) error {
	return dirError(d.root.WriteFile(name, mode, data))
}

// Remove deletes the file or symbolic link name; a missing name is not an
// error.
func (d *dirHandle) Remove(name string) error {
	return dirError(d.root.Remove(name))
}

// Mkdir creates the directory name with permissions 0700 whatever the umask.
func (d *dirHandle) Mkdir(name string) error {
	return dirError(d.root.Mkdir(name, dirPerm))
}

// Rmdir deletes the empty directory name.
func (d *dirHandle) Rmdir(name string) error {
	return dirError(d.root.Rmdir(name))
}

// Touch creates the regular file name with mode 0600, or sets its
// modification time to now.
func (d *dirHandle) Touch(name string) error {
	return dirError(d.root.Touch(name))
}

// Flock takes an exclusive flock(2) lock on the regular file name, creating it
// when missing, and waits until ctx ends, then answering the error of ctx
// wrapped. The returned function releases the lock and may be called more
// than once.
func (d *dirHandle) Flock(ctx context.Context, name string) (func(), error) {
	unlock, err := d.root.Flock(ctx, name)
	if err != nil {
		return nil, dirError(err)
	}
	return unlock, nil
}
