//go:build windows

package nofollow

import (
	"context"
	"io/fs"
)

type handle struct{}

// Open always fails with an error wrapping ErrUnsupported.
func Open(dir string) (*Root, error) {
	return nil, pathErr("open", dir, ErrUnsupported)
}

// Close always fails with an error wrapping ErrUnsupported.
func (r *Root) Close() error {
	return pathErr("close", ".", ErrUnsupported)
}

// Lstat always fails with an error wrapping ErrUnsupported.
func (r *Root) Lstat(name string) (fs.FileInfo, error) {
	return nil, pathErr("lstat", name, ErrUnsupported)
}

// ReadFile always fails with an error wrapping ErrUnsupported.
func (r *Root) ReadFile(name string, limit int64) ([]byte, error) {
	return nil, pathErr("read", name, ErrUnsupported)
}

// WriteFile always fails with an error wrapping ErrUnsupported.
func (r *Root) WriteFile(name string, mode fs.FileMode, data []byte) error {
	return pathErr("write", name, ErrUnsupported)
}

// MkdirAll always fails with an error wrapping ErrUnsupported.
func (r *Root) MkdirAll(name string, mode fs.FileMode) error {
	return pathErr("mkdir", name, ErrUnsupported)
}

// Mkdir always fails with an error wrapping ErrUnsupported.
func (r *Root) Mkdir(name string, mode fs.FileMode) error {
	return pathErr("mkdir", name, ErrUnsupported)
}

// Remove always fails with an error wrapping ErrUnsupported.
func (r *Root) Remove(name string) error {
	return pathErr("remove", name, ErrUnsupported)
}

// Rmdir always fails with an error wrapping ErrUnsupported.
func (r *Root) Rmdir(name string) error {
	return pathErr("rmdir", name, ErrUnsupported)
}

// Touch always fails with an error wrapping ErrUnsupported.
func (r *Root) Touch(name string) error {
	return pathErr("touch", name, ErrUnsupported)
}

// Symlink always fails with an error wrapping ErrUnsupported.
func (r *Root) Symlink(target, name string) error {
	return pathErr("symlink", name, ErrUnsupported)
}

// Readlink always fails with an error wrapping ErrUnsupported.
func (r *Root) Readlink(name string) (string, error) {
	return "", pathErr("readlink", name, ErrUnsupported)
}

// Walk always fails with an error wrapping ErrUnsupported.
func (r *Root) Walk(fn func(rel string, info fs.FileInfo) error) (skipped int, err error) {
	return 0, pathErr("walk", ".", ErrUnsupported)
}

// Flock always fails with an error wrapping ErrUnsupported.
func (r *Root) Flock(ctx context.Context, name string) (unlock func(), err error) {
	return nil, pathErr("flock", name, ErrUnsupported)
}
