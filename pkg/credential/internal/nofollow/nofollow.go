// Package nofollow provides a handle on an open directory whose methods reach
// files one level at a time without following any symbolic link on the way.
package nofollow

import (
	"errors"
	"io/fs"
	"strings"
)

var (
	// ErrSymlink reports that a level of the path is a symbolic link.
	ErrSymlink = errors.New("nofollow: path crosses a symbolic link")
	// ErrNotRegular reports that the final element of the path is not a regular file.
	ErrNotRegular = errors.New("nofollow: not a regular file")
	// ErrUnsupported reports that the package is not available on this platform.
	ErrUnsupported = errors.New("nofollow: not supported on this platform")
)

// Root is an open directory. Every method takes a name relative to it, written
// with "/" separators and satisfying io/fs.ValidPath, and opens it one level at
// a time with O_NOFOLLOW, so a symbolic link on any level fails the call with an
// error wrapping ErrSymlink. A name that is not valid fails with an error
// wrapping fs.ErrInvalid. A Root is safe for concurrent use.
type Root struct {
	h handle
}

// pathErr wraps err with the operation and the relative name; it returns nil
// for a nil err.
func pathErr(op, name string, err error) error {
	if err == nil {
		return nil
	}
	return &fs.PathError{Op: op, Path: name, Err: err}
}

// splitName validates name and returns its elements. The name "." is valid only
// when allowRoot is set and then has no elements.
func splitName(op, name string, allowRoot bool) ([]string, error) {
	if !fs.ValidPath(name) || (name == "." && !allowRoot) {
		return nil, pathErr(op, name, fs.ErrInvalid)
	}
	if name == "." {
		return nil, nil
	}
	return strings.Split(name, "/"), nil
}
