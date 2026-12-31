//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// writeFileFailed is the exit code of a write-file call that failed as a call: an unreadable
// request, standard input closing before the end frame, a write that failed.
const writeFileFailed = 1

// writeFileDirMode is the mode of a directory that Parents creates.
const writeFileDirMode = 0o700

// writeFileTempPrefix starts the name of the temporary file, which sits in the target's
// directory: ".speed-write-" and 32 lowercase hex digits. A SIGKILL leaves it behind.
const writeFileTempPrefix = ".speed-write-"

func init() { register(wire.SubWriteFile, writeFileHandler) }

// writeFileTempCreated, when set, runs right after the temporary file has been created.
var writeFileTempCreated func()

// writeFileHandler answers a write-file call: the request header and exactly Size bytes of data
// frames and an end frame in, then a WriteFileResponse and an end frame. It writes as the
// sandbox's run identity.
//
// The bytes go to a new file in the target's directory and replace the target by rename only
// after the end frame has arrived with exactly Size bytes. The new file has mode 0644 under the
// umask; when Mode is not zero it has exactly the Mode bits, set on its descriptor as soon as it
// is created, before any data is read, and not reduced by the umask. An existing file is
// replaced by the new one with the new mode; a symbolic link is replaced itself.
//
// A path that is not in its cleaned form (a trailing slash, a "." or ".." element, a repeated
// slash) is invalid before the file system is looked at. With Parents, the directories missing on
// the path are created before any data is read, each with mode 0700 and owned by the run
// identity, and they stay when the write fails later. An existing element of the path that is not
// a directory, a symbolic link included, is refused.
// A path the file system refuses as too long is invalid at whichever step meets it, and the levels
// created before that stay.
// A refusal known before any data arrives is answered at once, without reading the data frames.
// The temporary file is removed on every failure and on a signal. Standard error never names
// the path.
func writeFileHandler(ctx context.Context, inv invocation) int {
	req, ok := writeFileReadRequest(inv.Stdin)
	if !ok {
		complain(inv.Stderr, "supervisor: write-file: unreadable request\n")
		return writeFileFailed
	}
	code, refused, err := writeFilePrecheck(req)
	if err != nil {
		complain(inv.Stderr, "supervisor: write-file: cannot create the missing directories\n")
		return writeFileFailed
	}
	if refused {
		return writeFileAnswer(inv, code)
	}
	ctx, stopSignals := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stopSignals()

	dir := filepath.Dir(req.Path)
	f, name, err := writeFileCreateTemp(dir)
	if err != nil {
		if code, ok := writeFileCode(err); ok {
			return writeFileAnswer(inv, code)
		}
		complain(inv.Stderr, "supervisor: write-file: cannot create the temporary file\n")
		return writeFileFailed
	}
	if req.Mode != 0 {
		if err := f.Chmod(os.FileMode(req.Mode)); err != nil {
			_ = f.Close()
			_ = os.Remove(name)
			complain(inv.Stderr, "supervisor: write-file: cannot set the mode of the temporary file\n")
			return writeFileFailed
		}
	}
	if writeFileTempCreated != nil {
		writeFileTempCreated()
	}

	var mu sync.Mutex
	abandoned := false
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(name)
	}

	type result struct {
		code wire.Code
		ok   bool
	}
	done := make(chan result, 1)
	go func() {
		code, err := writeFileReceive(inv.Stdin, f, req.Size)
		if err != nil {
			cleanup()
			done <- result{}
			return
		}
		if code == wire.CodeOK {
			mu.Lock()
			if abandoned {
				mu.Unlock()
				done <- result{}
				return
			}
			if err := f.Close(); err != nil {
				_ = os.Remove(name)
				mu.Unlock()
				done <- result{}
				return
			}
			rerr := os.Rename(name, req.Path)
			mu.Unlock()
			if rerr != nil {
				_ = os.Remove(name)
				c, ok := writeFileRenameCode(rerr)
				done <- result{code: c, ok: ok}
				return
			}
			done <- result{code: wire.CodeOK, ok: true}
			return
		}
		cleanup()
		done <- result{code: code, ok: true}
	}()

	select {
	case <-ctx.Done():
		mu.Lock()
		abandoned = true
		cleanup()
		mu.Unlock()
		complain(inv.Stderr, "supervisor: write-file: interrupted\n")
		return writeFileFailed
	case res := <-done:
		if !res.ok {
			complain(inv.Stderr, "supervisor: write-file: the write failed\n")
			return writeFileFailed
		}
		return writeFileAnswer(inv, res.code)
	}
}

// writeFileReadRequest reads the request header; the data frames stay in r.
func writeFileReadRequest(r io.Reader) (wire.WriteFileRequest, bool) {
	var req wire.WriteFileRequest
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		return req, false
	}
	if err := wire.DecodeMessage(head.Payload, &req); err != nil {
		return req, false
	}
	return req, true
}

// writeFilePrecheck returns the refusal that is known before any data arrives. With Parents it
// first creates the missing directories on the path, once the refusals that need no look at the
// file system have passed. err is set when creating them failed in a way that has no Code.
func writeFilePrecheck(req wire.WriteFileRequest) (code wire.Code, refused bool, err error) {
	if !filepath.IsAbs(req.Path) {
		return wire.CodeInvalid, true, nil
	}
	// The temporary file is created in the lexical parent directory while the kernel resolves the
	// path as given, so a ".." behind a symbolic link would put the two in different directories.
	if filepath.Clean(req.Path) != req.Path {
		return wire.CodeInvalid, true, nil
	}
	if req.Size > req.Limit {
		return wire.CodeTooLarge, true, nil
	}
	if req.Parents {
		if code, refused, err := writeFileMakeParents(filepath.Dir(req.Path)); refused || err != nil {
			return code, refused, err
		}
	}
	info, lerr := os.Lstat(req.Path)
	switch {
	case lerr == nil:
		if info.IsDir() {
			return wire.CodeIsDirectory, true, nil
		}
	case errors.Is(lerr, syscall.ENOENT):
	default:
		if c, ok := writeFileCode(lerr); ok {
			return c, true, nil
		}
	}
	return "", false, nil
}

// writeFileMakeParents walks dir, a clean absolute path, from the root down and creates each
// level that does not exist. An existing level must be a directory, which is left as it is.
func writeFileMakeParents(dir string) (code wire.Code, refused bool, err error) {
	level := string(filepath.Separator)
	for name := range strings.SplitSeq(dir, string(filepath.Separator)) {
		if name == "" {
			continue
		}
		level = filepath.Join(level, name)
		if code, refused, err := writeFileEnsureDir(level); refused || err != nil {
			return code, refused, err
		}
	}
	return "", false, nil
}

// writeFileEnsureDir makes sure path is a directory, creating it with mode 0700 when it does not
// exist. A symbolic link is not a directory here, whatever it points to.
func writeFileEnsureDir(path string) (wire.Code, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, syscall.ENOENT) {
		err = os.Mkdir(path, writeFileDirMode)
		if err == nil {
			// The mode the umask left may be narrower than 0700.
			err = os.Chmod(path, writeFileDirMode)
			return writeFileParentsResult(err)
		}
		if !errors.Is(err, syscall.EEXIST) {
			return writeFileParentsResult(err)
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return writeFileParentsResult(err)
	}
	if !info.IsDir() {
		return wire.CodeNotDirectory, true, nil
	}
	return "", false, nil
}

// writeFileParentsResult turns the error of looking up or creating a directory into the result
// of writeFileEnsureDir: nil is a success, a refusal of permission is CodePermission, a name that
// is too long is CodeInvalid, and any other error is returned.
func writeFileParentsResult(err error) (wire.Code, bool, error) {
	if err == nil {
		return "", false, nil
	}
	if code, ok := writeFileCode(err); ok && (code == wire.CodePermission || code == wire.CodeInvalid) {
		return code, true, nil
	}
	return "", false, err
}

// writeFileCreateTemp creates the temporary file in dir, exclusively and without following a
// symbolic link.
func writeFileCreateTemp(dir string) (*os.File, string, error) {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, "", err
	}
	name := filepath.Join(dir, writeFileTempPrefix+hex.EncodeToString(suffix[:]))
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o644) //nolint:gosec // G302, G304: the mode is 0644 by contract and the name is a fresh random one in the caller's directory.
	if err != nil {
		return nil, "", err
	}
	return f, name, nil
}

// writeFileReceive copies the data frames into f until the end frame. It answers CodeOK when
// exactly size bytes arrived and CodeInvalid otherwise; bytes past size are read and dropped. A
// read or write that fails, or standard input ending before the end frame, is an error.
func writeFileReceive(r io.Reader, f *os.File, size int64) (wire.Code, error) {
	var received int64
	for {
		frame, err := wire.ReadFrame(r, wire.MaxDataPayload)
		if err != nil {
			return "", err
		}
		switch frame.Kind {
		case wire.KindEnd:
			if received != size {
				return wire.CodeInvalid, nil
			}
			return wire.CodeOK, nil
		case wire.KindData:
			if received > size-int64(len(frame.Payload)) {
				received = size + 1
				continue
			}
			if _, err := f.Write(frame.Payload); err != nil {
				return "", err
			}
			received += int64(len(frame.Payload))
		default:
			return "", wire.ErrMalformed
		}
	}
}

func writeFileAnswer(inv invocation, code wire.Code) int {
	payload, err := wire.EncodeMessage(wire.WriteFileResponse{Code: code})
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: payload})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: write-file: cannot write the answer\n")
		return writeFileFailed
	}
	return 0
}

// writeFileCode maps the error of looking up or creating in the target's directory to a Code.
// A path or element the file system refuses as too long is invalid.
func writeFileCode(err error) (code wire.Code, ok bool) {
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR):
		return wire.CodeNotFound, true
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EROFS):
		return wire.CodePermission, true
	case errors.Is(err, syscall.ENAMETOOLONG):
		return wire.CodeInvalid, true
	}
	return "", false
}

// writeFileRenameCode maps the error of the final rename to a Code. Only EBUSY, which a
// mounted file answers, is mount-target.
func writeFileRenameCode(err error) (code wire.Code, ok bool) {
	switch {
	case errors.Is(err, syscall.EBUSY):
		return wire.CodeMountTarget, true
	case errors.Is(err, syscall.EISDIR):
		return wire.CodeIsDirectory, true
	}
	return writeFileCode(err)
}
