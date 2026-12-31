package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"syscall"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
)

// writeDirMode is the mode of the parent directories a write or a placement
// creates.
const writeDirMode fs.FileMode = 0o700

// WriteFile writes content to p, an absolute path in the environment, through
// the environment's root without following a symbolic link on any level. The
// missing parent directories are created with mode 0700.
func (c *carrier) WriteFile(ctx context.Context, id, p string, mode fs.FileMode, content []byte) error {
	name, err := writeName(p)
	if err != nil {
		return err
	}
	root, err := c.writableRoot(ctx, id)
	if err != nil {
		return err
	}
	if root == nil {
		return writeRootGone(id)
	}
	if err = writeParents(root, name); err == nil {
		err = root.WriteFile(name, mode, content)
	}
	if err != nil {
		return fmt.Errorf("%s: writing %s in environment %s: %w", ModuleName, p, id, err)
	}
	return nil
}

// RemoveFile deletes the file p of the environment. A path that is not there,
// including one behind a missing directory or a symbolic link, and a root that
// no longer exists, succeed.
func (c *carrier) RemoveFile(ctx context.Context, id, p string) error {
	name, err := writeName(p)
	if err != nil {
		return err
	}
	root, err := c.writableRoot(ctx, id)
	if err != nil || root == nil {
		return err
	}
	if err = root.Remove(name); err != nil && !writeAbsent(err) {
		return fmt.Errorf("%s: removing %s in environment %s: %w", ModuleName, p, id, err)
	}
	return nil
}

// PlaceDir makes target a symbolic link to ref.Path inside the environment. A
// link that already holds ref.Path is left alone and one that holds another
// path is replaced; anything else at target is an error and stays.
func (c *carrier) PlaceDir(ctx context.Context, id string, ref credential.DirRef, target string) error {
	name, err := writeName(target)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(ref.Path) {
		return fmt.Errorf("%s: the directory path %q is not absolute: %w", ModuleName, ref.Path, fs.ErrInvalid)
	}
	root, err := c.writableRoot(ctx, id)
	if err != nil {
		return err
	}
	if root == nil {
		return writeRootGone(id)
	}
	if err = writePlaceLink(root, name, ref.Path); err != nil {
		return fmt.Errorf("%s: placing the directory at %s in environment %s: %w", ModuleName, target, id, err)
	}
	return nil
}

// UnplaceDir deletes the symbolic link at target, never what it points to.
// Nothing there, another kind of file there, a missing or a symbolic link
// parent, and a root that no longer exists, all succeed.
func (c *carrier) UnplaceDir(ctx context.Context, id string, target string) error {
	name, err := writeName(target)
	if err != nil {
		return err
	}
	root, err := c.writableRoot(ctx, id)
	if err != nil || root == nil {
		return err
	}
	if err = writeUnlink(root, name); err != nil {
		return fmt.Errorf("%s: removing the directory placed at %s in environment %s: %w", ModuleName, target, id, err)
	}
	return nil
}

// writeName turns p, an absolute path in the environment, into the name
// relative to the root that nofollow takes. The path is cleaned lexically, so
// no ".." survives it.
func writeName(p string) (string, error) {
	if !path.IsAbs(p) {
		return "", fmt.Errorf("%s: the path %q is not absolute: %w", ModuleName, p, fs.ErrInvalid)
	}
	cleaned := path.Clean(p)
	if cleaned == "/" {
		return "", fmt.Errorf("%s: the path %q is the root itself: %w", ModuleName, p, fs.ErrInvalid)
	}
	return cleaned[1:], nil
}

// writeRootGone answers a write into a closing environment whose root no
// longer exists.
func writeRootGone(id string) error {
	return fmt.Errorf("%w: the root of environment %s no longer exists", delivery.ErrNotRunning, id)
}

// writeParents creates the missing directories above name.
func writeParents(root *nofollow.Root, name string) error {
	dir := path.Dir(name)
	if dir == "." {
		return nil
	}
	return root.MkdirAll(dir, writeDirMode)
}

// writeAbsent reports whether err says that what a delete looks for is not
// there: missing, behind a symbolic link, or below something that is not a
// directory.
func writeAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, nofollow.ErrSymlink) || errors.Is(err, syscall.ENOTDIR)
}

// writePlaceLink makes name a symbolic link to dir.
func writePlaceLink(root *nofollow.Root, name, dir string) error {
	if err := writeParents(root, name); err != nil {
		return err
	}
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return root.Symlink(dir, name)
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink == 0:
		return fmt.Errorf("%s exists and is not a symbolic link: %w", name, fs.ErrExist)
	}
	current, err := root.Readlink(name)
	switch {
	case err == nil && current == dir:
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err = root.Remove(name); err != nil {
		return err
	}
	return root.Symlink(dir, name)
}

// writeUnlink deletes the symbolic link name when there is one.
func writeUnlink(root *nofollow.Root, name string) error {
	info, err := root.Lstat(name)
	switch {
	case err != nil && writeAbsent(err):
		return nil
	case err != nil:
		return err
	case info.Mode()&fs.ModeSymlink == 0:
		return nil
	}
	if err = root.Remove(name); err != nil && !errors.Is(err, nofollow.ErrNotRegular) {
		return err
	}
	return nil
}
