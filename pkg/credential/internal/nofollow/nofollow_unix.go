//go:build unix

package nofollow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	dirFlags     = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	lockInterval = 10 * time.Millisecond
	tempAttempts = 16
)

var (
	errTooLarge = errors.New("nofollow: file exceeds the size limit")
	renameat    = unix.Renameat
	readFD      = unix.Read
)

type handle struct {
	mu     sync.RWMutex
	fd     int
	closed bool
}

type dirRef struct {
	fd    int
	owned bool
}

func (d dirRef) close() {
	if d.owned {
		_ = unix.Close(d.fd)
	}
}

type fileInfo struct {
	name string
	st   unix.Stat_t
}

func (i *fileInfo) Name() string       { return i.name }
func (i *fileInfo) Size() int64        { return i.st.Size }
func (i *fileInfo) Mode() fs.FileMode  { return modeOf(&i.st) }
func (i *fileInfo) ModTime() time.Time { return time.Unix(i.st.Mtim.Unix()) }
func (i *fileInfo) IsDir() bool        { return i.st.Mode&unix.S_IFMT == unix.S_IFDIR }
func (i *fileInfo) Sys() any           { return &i.st }

func modeOf(st *unix.Stat_t) fs.FileMode {
	mode := fs.FileMode(st.Mode & 0o777)
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		mode |= fs.ModeDir
	case unix.S_IFLNK:
		mode |= fs.ModeSymlink
	case unix.S_IFIFO:
		mode |= fs.ModeNamedPipe
	case unix.S_IFSOCK:
		mode |= fs.ModeSocket
	case unix.S_IFCHR:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case unix.S_IFBLK:
		mode |= fs.ModeDevice
	}
	if st.Mode&unix.S_ISUID != 0 {
		mode |= fs.ModeSetuid
	}
	if st.Mode&unix.S_ISGID != 0 {
		mode |= fs.ModeSetgid
	}
	if st.Mode&unix.S_ISVTX != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}

func retry[T any](f func() (T, error)) (T, error) {
	for {
		v, err := f()
		if !errors.Is(err, unix.EINTR) {
			return v, err
		}
	}
}

func openat(dirfd int, name string, flags int, perm uint32) (int, error) {
	return retry(func() (int, error) { return unix.Openat(dirfd, name, flags, perm) })
}

func isWouldBlock(err error) bool {
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)
}

// refineOpenErr turns a failed open of the level seg below dirfd into
// ErrSymlink when that level is a symbolic link.
func refineOpenErr(dirfd int, seg string, err error) error {
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		var st unix.Stat_t
		if unix.Fstatat(dirfd, seg, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
			return ErrSymlink
		}
	}
	return err
}

// openDirs opens the directory reached from base through segs. With no
// segments it returns base itself, which the caller must not close.
func openDirs(base int, segs []string) (dirRef, error) {
	cur := dirRef{fd: base}
	for _, seg := range segs {
		next, err := openat(cur.fd, seg, dirFlags, 0)
		if err != nil {
			err = refineOpenErr(cur.fd, seg, err)
			cur.close()
			return dirRef{}, err
		}
		cur.close()
		cur = dirRef{fd: next, owned: true}
	}
	return cur, nil
}

// Open opens dir, resolving dir itself in the usual way. Later access goes
// through the returned Root only.
func Open(dir string) (*Root, error) {
	fd, err := retry(func() (int, error) {
		return unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	})
	if err != nil {
		return nil, pathErr("open", dir, err)
	}
	return &Root{h: handle{fd: fd}}, nil
}

// Close releases the directory. Every method fails after Close, Close included.
func (r *Root) Close() error {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	if r.h.closed {
		return pathErr("close", ".", fs.ErrClosed)
	}
	r.h.closed = true
	return unix.Close(r.h.fd)
}

// enter takes the read lock when the Root is open; the caller releases it.
func (r *Root) enter(op, name string) error {
	r.h.mu.RLock()
	if r.h.closed {
		r.h.mu.RUnlock()
		return pathErr(op, name, fs.ErrClosed)
	}
	return nil
}

// parentOf validates name and opens the directory that holds its last
// element. The caller holds the read lock and closes the result.
func (r *Root) parentOf(op, name string) (dirRef, string, error) {
	segs, err := splitName(op, name, false)
	if err != nil {
		return dirRef{}, "", err
	}
	d, err := openDirs(r.h.fd, segs[:len(segs)-1])
	if err != nil {
		return dirRef{}, "", pathErr(op, name, err)
	}
	return d, segs[len(segs)-1], nil
}

// Lstat describes name without following a symbolic link on its last level.
// The name "." describes the root itself.
func (r *Root) Lstat(name string) (fs.FileInfo, error) {
	segs, err := splitName("lstat", name, true)
	if err != nil {
		return nil, err
	}
	if err = r.enter("lstat", name); err != nil {
		return nil, err
	}
	defer r.h.mu.RUnlock()
	info := &fileInfo{name: "."}
	if len(segs) == 0 {
		if err = unix.Fstat(r.h.fd, &info.st); err != nil {
			return nil, pathErr("lstat", name, err)
		}
		return info, nil
	}
	d, err := openDirs(r.h.fd, segs[:len(segs)-1])
	if err != nil {
		return nil, pathErr("lstat", name, err)
	}
	defer d.close()
	info.name = segs[len(segs)-1]
	if err = unix.Fstatat(d.fd, info.name, &info.st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, pathErr("lstat", name, err)
	}
	return info, nil
}

// openRegular opens the last element below d, which must be a regular file:
// a symbolic link fails with ErrSymlink and any other type with ErrNotRegular,
// without blocking on a pipe. With create set a missing file is created with
// mode 0600, exactly and not reduced by the umask; an existing file keeps its
// permissions.
func openRegular(d dirRef, last string, flags int, create bool) (int, error) {
	var st unix.Stat_t
	created := false
	openFlags := flags
	err := unix.Fstatat(d.fd, last, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil:
		if err = checkRegular(&st); err != nil {
			return -1, err
		}
	case create && errors.Is(err, unix.ENOENT):
		openFlags |= unix.O_CREAT | unix.O_EXCL
		created = true
	default:
		return -1, err
	}
	fd, err := openat(d.fd, last, openFlags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
	if err != nil {
		switch {
		case created && errors.Is(err, unix.EEXIST):
			return openRegular(d, last, flags, false)
		case errors.Is(err, unix.ELOOP):
			return -1, ErrSymlink
		case errors.Is(err, unix.EISDIR), errors.Is(err, unix.ENXIO):
			return -1, ErrNotRegular
		}
		return -1, err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if err := checkRegular(&st); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if created {
		if err := unix.Fchmod(fd, 0o600); err != nil {
			_ = unix.Close(fd)
			return -1, err
		}
	}
	return fd, nil
}

func checkRegular(st *unix.Stat_t) error {
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		return nil
	case unix.S_IFLNK:
		return ErrSymlink
	}
	return ErrNotRegular
}

// ReadFile returns the content of the regular file name. It fails without
// reading when the file is larger than limit bytes, and reads at most limit
// plus one byte when the file grows meanwhile.
func (r *Root) ReadFile(name string, limit int64) ([]byte, error) {
	if err := r.enter("read", name); err != nil {
		return nil, err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("read", name)
	if err != nil {
		return nil, err
	}
	defer d.close()
	fd, err := openRegular(d, last, unix.O_RDONLY, false)
	if err != nil {
		return nil, pathErr("read", name, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, pathErr("read", name, err)
	}
	if st.Size > limit {
		return nil, pathErr("read", name, errTooLarge)
	}
	buf := make([]byte, 0, st.Size+1)
	for {
		if len(buf) == cap(buf) {
			buf = slices.Grow(buf, 512)
		}
		end := cap(buf)
		if int64(end) > limit {
			end = int(limit) + 1
		}
		n, err := retry(func() (int, error) { return readFD(fd, buf[len(buf):end]) })
		if err != nil {
			return nil, pathErr("read", name, err)
		}
		if n == 0 {
			return buf, nil
		}
		buf = buf[:len(buf)+n]
		if int64(len(buf)) > limit {
			return nil, pathErr("read", name, errTooLarge)
		}
	}
}

func writeAll(fd int, data []byte) error {
	for len(data) > 0 {
		n, err := retry(func() (int, error) { return unix.Write(fd, data) })
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// WriteFile replaces the regular file name, creating it when missing, with
// data and permissions mode.Perm(), exactly as given and not reduced by the
// umask. The data goes to a temporary file in the same directory that is then
// renamed into place, and no temporary file is left behind on failure. The
// directory holding name must exist.
func (r *Root) WriteFile(name string, mode fs.FileMode, data []byte) error {
	if err := r.enter("write", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("write", name)
	if err != nil {
		return err
	}
	defer d.close()
	var st unix.Stat_t
	err = unix.Fstatat(d.fd, last, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil:
		err = checkRegular(&st)
		if err != nil {
			return pathErr("write", name, err)
		}
	case !errors.Is(err, unix.ENOENT):
		return pathErr("write", name, err)
	}
	tmp, fd, err := createTemp(d.fd)
	if err != nil {
		return pathErr("write", name, err)
	}
	err = writeAll(fd, data)
	if err == nil {
		err = unix.Fchmod(fd, uint32(mode.Perm()))
	}
	if err == nil {
		_, err = retry(func() (struct{}, error) { return struct{}{}, unix.Fsync(fd) })
	}
	if closeErr := unix.Close(fd); err == nil {
		err = closeErr
	}
	if err == nil {
		err = renameat(d.fd, tmp, d.fd, last)
	}
	if err != nil {
		_ = unix.Unlinkat(d.fd, tmp, 0)
		return pathErr("write", name, err)
	}
	return nil
}

func createTemp(dirfd int) (string, int, error) {
	var lastErr error
	for range tempAttempts {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", -1, err
		}
		tmp := ".nofollow-" + hex.EncodeToString(b[:]) + ".tmp"
		fd, err := openat(dirfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err == nil {
			return tmp, fd, nil
		}
		if !errors.Is(err, unix.EEXIST) {
			return "", -1, err
		}
		lastErr = err
	}
	return "", -1, lastErr
}

// mkdirOpen creates the directory last below dirfd with permissions perm,
// exactly as given and not reduced by the umask, and returns it opened.
func mkdirOpen(dirfd int, last string, perm uint32) (int, error) {
	if err := unix.Mkdirat(dirfd, last, perm); err != nil {
		return -1, err
	}
	fd, err := openat(dirfd, last, dirFlags, 0)
	if err != nil {
		return -1, refineOpenErr(dirfd, last, err)
	}
	if err := unix.Fchmod(fd, perm); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// MkdirAll creates name and any missing parent directories with permissions
// mode.Perm(). Directories that already exist are used as they are.
func (r *Root) MkdirAll(name string, mode fs.FileMode) error {
	segs, err := splitName("mkdir", name, false)
	if err != nil {
		return err
	}
	if err := r.enter("mkdir", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	perm := uint32(mode.Perm())
	cur := dirRef{fd: r.h.fd}
	for _, seg := range segs {
		next, err := openat(cur.fd, seg, dirFlags, 0)
		if errors.Is(err, unix.ENOENT) {
			next, err = mkdirOpen(cur.fd, seg, perm)
			if errors.Is(err, unix.EEXIST) {
				next, err = openat(cur.fd, seg, dirFlags, 0)
			}
		}
		if err != nil {
			err = refineOpenErr(cur.fd, seg, err)
			cur.close()
			return pathErr("mkdir", name, err)
		}
		cur.close()
		cur = dirRef{fd: next, owned: true}
	}
	cur.close()
	return nil
}

// Mkdir creates the single directory name with permissions mode.Perm(),
// exactly as given and not reduced by the umask. Its parent must exist.
func (r *Root) Mkdir(name string, mode fs.FileMode) error {
	if err := r.enter("mkdir", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("mkdir", name)
	if err != nil {
		return err
	}
	defer d.close()
	fd, err := mkdirOpen(d.fd, last, uint32(mode.Perm()))
	if err != nil {
		return pathErr("mkdir", name, err)
	}
	return pathErr("mkdir", name, unix.Close(fd))
}

// Remove deletes the file or symbolic link name, and succeeds when it does not
// exist. It does not delete directories: that fails with ErrNotRegular.
func (r *Root) Remove(name string) error {
	if err := r.enter("remove", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("remove", name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer d.close()
	err = unix.Unlinkat(d.fd, last, 0)
	switch {
	case err == nil, errors.Is(err, unix.ENOENT):
		return nil
	case errors.Is(err, unix.EISDIR), errors.Is(err, unix.EPERM):
		var st unix.Stat_t
		if unix.Fstatat(d.fd, last, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR {
			err = ErrNotRegular
		}
	}
	return pathErr("remove", name, err)
}

// Rmdir deletes the empty directory name. A symbolic link at name is deleted
// itself and its target is left alone.
func (r *Root) Rmdir(name string) error {
	if err := r.enter("rmdir", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("rmdir", name)
	if err != nil {
		return err
	}
	defer d.close()
	flags := unix.AT_REMOVEDIR
	var st unix.Stat_t
	if unix.Fstatat(d.fd, last, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
		flags = 0
	}
	return pathErr("rmdir", name, unix.Unlinkat(d.fd, last, flags))
}

// Touch creates the regular file name when it is missing, with mode 0600, and
// sets its modification time to now.
func (r *Root) Touch(name string) error {
	if err := r.enter("touch", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("touch", name)
	if err != nil {
		return err
	}
	defer d.close()
	fd, err := openRegular(d, last, unix.O_RDONLY, true)
	if err != nil {
		return pathErr("touch", name, err)
	}
	if err := unix.Close(fd); err != nil {
		return pathErr("touch", name, err)
	}
	return pathErr("touch", name, unix.UtimesNanoAt(d.fd, last, nil, unix.AT_SYMLINK_NOFOLLOW))
}

// Symlink creates the symbolic link name holding target exactly as given.
// The target is never resolved.
func (r *Root) Symlink(target, name string) error {
	if err := r.enter("symlink", name); err != nil {
		return err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("symlink", name)
	if err != nil {
		return err
	}
	defer d.close()
	return pathErr("symlink", name, unix.Symlinkat(target, d.fd, last))
}

// Readlink returns the target of the symbolic link name exactly as stored,
// without resolving it. A link on a middle level fails with ErrSymlink, and a
// last level that is not a symbolic link with an error wrapping fs.ErrInvalid.
func (r *Root) Readlink(name string) (string, error) {
	if err := r.enter("readlink", name); err != nil {
		return "", err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("readlink", name)
	if err != nil {
		return "", err
	}
	defer d.close()
	buf := make([]byte, 256)
	for {
		n, err := retry(func() (int, error) { return unix.Readlinkat(d.fd, last, buf) })
		switch {
		case err == nil && n < len(buf):
			return string(buf[:n]), nil
		case err == nil:
			buf = make([]byte, 2*len(buf))
		case errors.Is(err, unix.EINVAL):
			return "", pathErr("readlink", name, fmt.Errorf("not a symbolic link: %w", fs.ErrInvalid))
		default:
			return "", pathErr("readlink", name, err)
		}
	}
}

type walker struct {
	fn      func(rel string, info fs.FileInfo) error
	skipped int
}

// Walk calls fn for every regular file below the root, in lexical order within
// each directory, with its slash-separated relative path, which is also the
// Name of the info. It enters real directories only; symbolic links, pipes,
// devices and sockets are counted in skipped. When fn returns an error the
// walk stops and Walk returns it unchanged. fn may call methods of the Root.
func (r *Root) Walk(fn func(rel string, info fs.FileInfo) error) (skipped int, err error) {
	if err = r.enter("walk", "."); err != nil {
		return 0, err
	}
	fd, err := openat(r.h.fd, ".", dirFlags, 0)
	r.h.mu.RUnlock()
	if err != nil {
		return 0, pathErr("walk", ".", err)
	}
	w := &walker{fn: fn}
	err = w.dir(fd, "")
	return w.skipped, err
}

// dir walks the directory fd, taking ownership of it.
func (w *walker) dir(fd int, prefix string) error {
	f := os.NewFile(uintptr(fd), prefix)
	defer func() { _ = f.Close() }()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return pathErr("walk", strings.TrimSuffix(prefix, "/"), err)
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		name := entry.Name()
		rel := prefix + name
		info := &fileInfo{name: rel}
		if err := unix.Fstatat(fd, name, &info.st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return pathErr("walk", rel, err)
		}
		switch info.st.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			if err := w.fn(rel, info); err != nil {
				return err
			}
		case unix.S_IFDIR:
			sub, err := openat(fd, name, dirFlags, 0)
			switch {
			case err == nil:
				if err = w.dir(sub, rel+"/"); err != nil {
					return err
				}
			case errors.Is(err, unix.ENOENT):
			case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
				w.skipped++
			default:
				return pathErr("walk", rel, err)
			}
		default:
			w.skipped++
		}
	}
	return nil
}

// Flock takes an exclusive advisory lock on the regular file name, creating it
// when missing, and waits for it until ctx ends. It returns the error of ctx,
// wrapped, when ctx ends first. The returned unlock function releases the lock
// and may be called more than once.
func (r *Root) Flock(ctx context.Context, name string) (unlock func(), err error) {
	if err = ctx.Err(); err != nil {
		return nil, pathErr("flock", name, err)
	}
	fd, err := r.openLockFile(name)
	if err != nil {
		return nil, err
	}
	for {
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !isWouldBlock(err) {
			_ = unix.Close(fd)
			return nil, pathErr("flock", name, err)
		}
		timer := time.NewTimer(lockInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = unix.Close(fd)
			return nil, pathErr("flock", name, ctx.Err())
		case <-timer.C:
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = unix.Flock(fd, unix.LOCK_UN)
			_ = unix.Close(fd)
		})
	}, nil
}

func (r *Root) openLockFile(name string) (int, error) {
	if err := r.enter("flock", name); err != nil {
		return -1, err
	}
	defer r.h.mu.RUnlock()
	d, last, err := r.parentOf("flock", name)
	if err != nil {
		return -1, err
	}
	defer d.close()
	fd, err := openRegular(d, last, unix.O_RDONLY, true)
	if err != nil {
		return -1, pathErr("flock", name, err)
	}
	return fd, nil
}
